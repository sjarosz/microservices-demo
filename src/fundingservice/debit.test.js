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

const test = require('node:test');
const assert = require('node:assert');
const debit = require('./debit');

const request = (account = {}) => ({
  amount: { currency_code: 'USD', units: '2500', nanos: 50000000 },
  bank_account: {
    account_holder: 'Alex Morgan',
    routing_number: '110000000',
    account_number: '000123456789',
    account_type: 'checking',
    ...account
  }
});

test('debits a valid account', () => {
  assert.match(debit(request()).transaction_id, /^[0-9a-f-]{36}$/);
});

for (const [name, account] of [
  ['no account holder', { account_holder: ' ' }],
  ['wrong check digit', { routing_number: '110000001' }],
  ['short routing number', { routing_number: '11000000' }],
  ['all-zero routing number', { routing_number: '000000000' }],
  ['letters in the account number', { account_number: '12AB5678' }],
  ['unknown account type', { account_type: 'credit' }]
]) {
  test(`refuses ${name} as an invalid argument`, () => {
    assert.throws(() => debit(request(account)), { code: 3 });
  });
}
