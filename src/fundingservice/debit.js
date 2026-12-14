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

const { v4: uuidv4 } = require('uuid');
const pino = require('pino');

const logger = pino({
  name: 'fundingservice-debit',
  messageKey: 'message',
  formatters: {
    level (logLevelString, logLevelNum) {
      return { severity: logLevelString }
    }
  }
});

const INVALID_ARGUMENT = 3; // gRPC status code

class InvalidBankAccount extends Error {
  constructor (reason) {
    super(`We can't use this bank account: ${reason}`);
    this.code = INVALID_ARGUMENT;
  }
}

/** Whether a routing number has nine digits and a correct ABA check digit. */
function validRoutingNumber (routingNumber) {
  if (!/^\d{9}$/.test(routingNumber) || routingNumber === '000000000') { return false; }
  const weights = [3, 7, 1, 3, 7, 1, 3, 7, 1];
  const sum = weights.reduce((total, weight, i) => total + weight * Number(routingNumber[i]), 0);
  return sum % 10 === 0;
}

/**
 * Checks the client's bank account and (pretends to) debit it.
 *
 * @param {*} request
 * @return transaction_id - a random uuid.
 */
module.exports = function debit (request) {
  const { amount, bank_account: account } = request;
  if (!amount || !account) { throw new InvalidBankAccount('the amount or the account is missing.'); }

  if (!account.account_holder.trim()) { throw new InvalidBankAccount('the account holder is missing.'); }
  if (!validRoutingNumber(account.routing_number)) { throw new InvalidBankAccount('the routing number is not valid.'); }
  if (!/^\d{4,17}$/.test(account.account_number)) { throw new InvalidBankAccount('the account number must have 4 to 17 digits.'); }
  if (!['checking', 'savings'].includes(account.account_type)) { throw new InvalidBankAccount('choose a checking or a savings account.'); }

  // Never log the full account number.
  const cents = String(Math.trunc(amount.nanos / 10000000)).padStart(2, '0');
  logger.info(`Debit processed: ${account.account_type} account ending ${account.account_number.slice(-4)}, ` +
    `amount ${amount.currency_code} ${amount.units}.${cents}`);

  return { transaction_id: uuidv4() };
};

module.exports.validRoutingNumber = validRoutingNumber;
