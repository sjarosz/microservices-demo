// Copyright 2018 Google LLC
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
using System.Threading.Tasks;
using Grpc.Net.Client;
using Cymbalinvestments;
using Microsoft.AspNetCore.Hosting;
using Microsoft.AspNetCore.TestHost;
using Microsoft.Extensions.Hosting;
using Xunit;
using static Cymbalinvestments.ProposalService;

namespace proposalservice.tests
{
    public class ProposalServiceTests
    {
        private readonly IHostBuilder _host;

        public ProposalServiceTests()
        {
            _host = new HostBuilder().ConfigureWebHost(webBuilder =>
            {
                webBuilder
                    .UseStartup<Startup>()
                    .UseTestServer();
            });
        }

        [Fact]
        public async Task GetItem_NoAddItemBefore_EmptyProposalReturned()
        {
            // Setup test server and client
            using var server = await _host.StartAsync();
            var httpClient = server.GetTestClient();

            string userId = Guid.NewGuid().ToString();

            // Create a GRPC communication channel between the client and the server
            var channel = GrpcChannel.ForAddress(httpClient.BaseAddress, new GrpcChannelOptions
            {
                HttpClient = httpClient
            });

            var proposalClient = new ProposalServiceClient(channel);

            var request = new GetProposalRequest
            {
                UserId = userId,
            };

            var proposal = await proposalClient.GetProposalAsync(request);
            Assert.NotNull(proposal);

            // All grpc objects implement IEquitable, so we can compare equality with by-value semantics
            Assert.Equal(new Proposal(), proposal);
        }

        [Fact]
        public async Task AddItem_ItemExists_Updated()
        {
            // Setup test server and client
            using var server = await _host.StartAsync();
            var httpClient = server.GetTestClient();

            string userId = Guid.NewGuid().ToString();

            // Create a GRPC communication channel between the client and the server
            var channel = GrpcChannel.ForAddress(httpClient.BaseAddress, new GrpcChannelOptions
            {
                HttpClient = httpClient
            });

            var client = new ProposalServiceClient(channel);
            var request = new AddItemRequest
            {
                UserId = userId,
                Item = new ProposalItem
                {
                    FundId = "1",
                    Shares = 1
                }
            };

            // First add - nothing should fail
            await client.AddItemAsync(request);

            // Second add of existing fund - quantity should be updated
            await client.AddItemAsync(request);

            var getProposalRequest = new GetProposalRequest
            {
                UserId = userId
            };
            var proposal = await client.GetProposalAsync(getProposalRequest);
            Assert.NotNull(proposal);
            Assert.Equal(userId, proposal.UserId);
            Assert.Single(proposal.Items);
            Assert.Equal(2, proposal.Items[0].Shares);

            // Cleanup
            await client.EmptyProposalAsync(new EmptyProposalRequest { UserId = userId });
        }

        [Fact]
        public async Task AddItem_New_Inserted()
        {
            // Setup test server and client
            using var server = await _host.StartAsync();
            var httpClient = server.GetTestClient();

            string userId = Guid.NewGuid().ToString();

            // Create a GRPC communication channel between the client and the server
            var channel = GrpcChannel.ForAddress(httpClient.BaseAddress, new GrpcChannelOptions
            {
                HttpClient = httpClient
            });

            // Create a proxy object to work with the server
            var client = new ProposalServiceClient(channel);

            var request = new AddItemRequest
            {
                UserId = userId,
                Item = new ProposalItem
                {
                    FundId = "1",
                    Shares = 1
                }
            };

            await client.AddItemAsync(request);

            var getProposalRequest = new GetProposalRequest
            {
                UserId = userId
            };
            var proposal = await client.GetProposalAsync(getProposalRequest);
            Assert.NotNull(proposal);
            Assert.Equal(userId, proposal.UserId);
            Assert.Single(proposal.Items);

            await client.EmptyProposalAsync(new EmptyProposalRequest { UserId = userId });
            proposal = await client.GetProposalAsync(getProposalRequest);
            Assert.Empty(proposal.Items);
        }
    }
}
