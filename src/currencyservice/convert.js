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

// Currencies whose smallest unit is the whole unit. The others have cents.
const NO_CENTS = new Set(['JPY', 'KRW', 'ISK', 'HUF', 'IDR']);

/**
 * Converts an amount of money, rounded to the smallest unit of the target currency.
 *
 * @param {*} from { currency_code, units, nanos }
 * @param {string} toCode
 * @param {*} rates how much one euro is worth in each currency
 */
module.exports = function convert (from, toCode, rates) {
  if (!(from.currency_code in rates)) { throw new Error(`unsupported currency ${from.currency_code}`); }
  if (!(toCode in rates)) { throw new Error(`unsupported currency ${toCode}`); }

  // The same currency stays exactly as it is: no trip through euros.
  if (from.currency_code === toCode) {
    return { currency_code: toCode, units: Number(from.units), nanos: from.nanos };
  }

  const amount = (Number(from.units) + from.nanos / 1e9) / rates[from.currency_code] * rates[toCode];
  const perUnit = NO_CENTS.has(toCode) ? 1 : 100;
  const smallest = Math.round(amount * perUnit);
  const units = Math.trunc(smallest / perUnit);
  return { currency_code: toCode, units, nanos: (smallest - units * perUnit) * (1e9 / perUnit) };
};
