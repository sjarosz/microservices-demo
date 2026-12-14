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
using System.Linq;
using System.Threading.Tasks;
using Grpc.Core;
using Microsoft.Extensions.Caching.Distributed;
using Google.Protobuf;

namespace proposalservice.proposalstore
{
    public class RedisProposalStore : IProposalStore
    {
        private readonly IDistributedCache _cache;

        public RedisProposalStore(IDistributedCache cache)
        {
            _cache = cache;
        }

        public async Task AddItemAsync(string userId, string fundId, int quantity)
        {
            Console.WriteLine($"AddItemAsync called with userId={userId}, fundId={fundId}, quantity={quantity}");

            try
            {
                Cymbalinvestments.Proposal proposal;
                var value = await _cache.GetAsync(userId);
                if (value == null)
                {
                    proposal = new Cymbalinvestments.Proposal();
                    proposal.UserId = userId;
                    proposal.Items.Add(new Cymbalinvestments.ProposalItem { FundId = fundId, Shares = quantity });
                }
                else
                {
                    proposal = Cymbalinvestments.Proposal.Parser.ParseFrom(value);
                    var existingItem = proposal.Items.SingleOrDefault(i => i.FundId == fundId);
                    if (existingItem == null)
                    {
                        proposal.Items.Add(new Cymbalinvestments.ProposalItem { FundId = fundId, Shares = quantity });
                    }
                    else
                    {
                        existingItem.Shares += quantity;
                    }
                }
                await _cache.SetAsync(userId, proposal.ToByteArray());
            }
            catch (Exception ex)
            {
                throw new RpcException(new Status(StatusCode.FailedPrecondition, $"Can't access proposal storage. {ex}"));
            }
        }

        public async Task EmptyProposalAsync(string userId)
        {
            Console.WriteLine($"EmptyProposalAsync called with userId={userId}");

            try
            {
                var proposal = new Cymbalinvestments.Proposal();
                await _cache.SetAsync(userId, proposal.ToByteArray());
            }
            catch (Exception ex)
            {
                throw new RpcException(new Status(StatusCode.FailedPrecondition, $"Can't access proposal storage. {ex}"));
            }
        }

        public async Task<Cymbalinvestments.Proposal> GetProposalAsync(string userId)
        {
            Console.WriteLine($"GetProposalAsync called with userId={userId}");

            try
            {
                // Access the proposal from the cache
                var value = await _cache.GetAsync(userId);

                if (value != null)
                {
                    return Cymbalinvestments.Proposal.Parser.ParseFrom(value);
                }

                // We decided to return empty proposal in cases when user wasn't in the cache before
                return new Cymbalinvestments.Proposal();
            }
            catch (Exception ex)
            {
                throw new RpcException(new Status(StatusCode.FailedPrecondition, $"Can't access proposal storage. {ex}"));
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
