// Copyright 2021 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

using System;
using Grpc.Core;
using Npgsql;
using Microsoft.Extensions.Configuration;
using System.Threading.Tasks;
using Google.Api.Gax.ResourceNames;
using Google.Cloud.SecretManager.V1;
 
namespace proposalservice.proposalstore
{
    public class AlloyDBProposalStore : IProposalStore
    {
        private readonly string tableName;
        private readonly string connectionString;

        public AlloyDBProposalStore(IConfiguration configuration)
        {
            // Create a Cloud Secrets client.
            SecretManagerServiceClient client = SecretManagerServiceClient.Create();
            var projectId = configuration["PROJECT_ID"];
            var secretId = configuration["ALLOYDB_SECRET_NAME"];
            SecretVersionName secretVersionName = new SecretVersionName(projectId, secretId, "latest");

            AccessSecretVersionResponse result = client.AccessSecretVersion(secretVersionName);
            // Convert the payload to a string. Payloads are bytes by default.
            string alloyDBPassword = result.Payload.Data.ToStringUtf8().TrimEnd('\r', '\n');
        
            // TODO: Create a separate user for connecting within the application
            // rather than using our superuser
            string alloyDBUser = "postgres";
            string databaseName = configuration["ALLOYDB_DATABASE_NAME"];
            // TODO: Consider splitting workloads into read vs. write and take
            // advantage of the AlloyDB read pools
            string primaryIPAddress = configuration["ALLOYDB_PRIMARY_IP"];
            connectionString = "Host="          +
                               primaryIPAddress +
                               ";Username="     +
                               alloyDBUser      +
                               ";Password="     +
                               alloyDBPassword  +
                               ";Database="     +
                               databaseName;

            tableName = configuration["ALLOYDB_TABLE_NAME"];
        }


    public async Task AddItemAsync(string userId, string fundId, int quantity)
    {
        Console.WriteLine($"AddItemAsync for {userId} called");
        try
        {
            await using var dataSource = NpgsqlDataSource.Create(connectionString);

            var fetchCmd = $"SELECT quantity FROM {tableName} WHERE userID='{userId}' AND fundID='{fundId}'";
            var currentQuantity = 0;
            var cmdRead = dataSource.CreateCommand(fetchCmd);
            await using (var reader = await cmdRead.ExecuteReaderAsync())
            {
                while (await reader.ReadAsync())
                    currentQuantity += reader.GetInt32(0);
            }

            var totalQuantity = quantity + currentQuantity;

            // Use INSERT ... ON CONFLICT to prevent duplicate key error
            var insertCmd = $@"
                INSERT INTO {tableName} (userId, fundId, quantity)
                VALUES ('{userId}', '{fundId}', {totalQuantity})
                ON CONFLICT (userId, fundId)
                DO UPDATE SET quantity = {totalQuantity};
            ";

            await using (var cmdInsert = dataSource.CreateCommand(insertCmd))
            {
                await Task.Run(() =>
                {
                    return cmdInsert.ExecuteNonQueryAsync();
                });
            }
        }
        catch (Exception ex)
        {   
            throw new RpcException(
                new Status(StatusCode.FailedPrecondition, $"Unable to access proposal storage due to an internal error. {ex}"));
        }
    }


        public async Task<Cymbalinvestments.Proposal> GetProposalAsync(string userId)
        {
            Console.WriteLine($"GetProposalAsync called for userId={userId}");
            Cymbalinvestments.Proposal proposal = new();
            proposal.UserId = userId;
            try
            {
                await using var dataSource = NpgsqlDataSource.Create(connectionString);

                var proposalFetchCmd = $"SELECT fundId, quantity FROM {tableName} WHERE userId = '{userId}'";
                var cmd = dataSource.CreateCommand(proposalFetchCmd);
                await using (var reader = await cmd.ExecuteReaderAsync())
                {
                    while (await reader.ReadAsync())
                    {
                        Cymbalinvestments.ProposalItem item = new()
                        {
                            FundId = reader.GetString(0),
                            Shares = reader.GetInt32(1)
                        };
                        proposal.Items.Add(item);
                    }
                }
                await Task.Run(() =>
                {
                    return proposal;
                });
            }
            catch (Exception ex)
            {
                throw new RpcException(
                    new Status(StatusCode.FailedPrecondition, $"Unable to access proposal storage due to an internal error. {ex}"));
            }
            return proposal;
        }


        public async Task EmptyProposalAsync(string userId)
        {
            Console.WriteLine($"EmptyProposalAsync called for userId={userId}");

            try
            {
                await using var dataSource = NpgsqlDataSource.Create(connectionString);
                var deleteCmd = $"DELETE FROM {tableName} WHERE userID = '{userId}'";
                await using (var cmd = dataSource.CreateCommand(deleteCmd))
                {
                    await Task.Run(() =>
                    {
                        return cmd.ExecuteNonQueryAsync();
                    });
                }
            }
            catch (Exception ex)
            {
                throw new RpcException(
                    new Status(StatusCode.FailedPrecondition, $"Unable to access proposal storage due to an internal error. {ex}"));
            }
        }

        public bool Ping()
        {
            try
            {
                return true;
            }
            catch (Exception)
            {
                return false;
            }
        }
    }
}

