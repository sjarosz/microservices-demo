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
const convert = require('./convert');
const rates = require('./data/currency_conversion.json');

const money = (currency_code, units, nanos = 0) => ({ currency_code, units, nanos });

test('the same currency is unchanged', () => {
  assert.deepStrictEqual(convert(money('USD', '84', 370000000), 'USD', rates), money('USD', 84, 370000000));
});

test('rounds to the nearest cent, and carries into the units', () => {
  const simple = { EUR: 1, USD: 1.1, XXX: 0.9999 };
  assert.deepStrictEqual(convert(money('USD', 11), 'EUR', simple), money('EUR', 10));
  assert.deepStrictEqual(convert(money('EUR', 10), 'XXX', simple), money('XXX', 10));
  assert.deepStrictEqual(convert(money('EUR', 0, 10000000), 'USD', simple), money('USD', 0, 10000000));
});

test('yen have no cents', () => {
  assert.strictEqual(convert(money('USD', 84, 370000000), 'JPY', rates).nanos, 0);
});

test('refuses a currency it does not know', () => {
  assert.throws(() => convert(money('USD', 1), 'ABC', rates), /unsupported currency ABC/);
});
