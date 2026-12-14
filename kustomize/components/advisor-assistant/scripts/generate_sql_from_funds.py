# Copyright 2024 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     https://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

import json

table_name = "catalog_items"


def text(value):
    """A SQL string literal."""
    return "'" + value.replace("'", "''") + "'"


# Load the funds JSON
with open("funds.json", 'r') as f:
    data = json.load(f)

# Generate SQL INSERT statements
for fund in data['funds']:
    row = {
        'id': text(fund['id']),
        'name': text(fund['name']),
        'description': text(fund['description']),
        'picture': text(fund['picture']),
        'nav_usd_currency_code': text(fund['navUsd']['currencyCode']),
        'nav_usd_units': fund['navUsd']['units'],
        'nav_usd_nanos': fund['navUsd']['nanos'],
        'categories': text(','.join(fund['categories'])),
        'ticker': text(fund['ticker']),
        'asset_class': text(fund['assetClass']),
        'region': text(fund['region']),
        'risk_level': fund['riskLevel'],
        'expense_ratio_bps': fund['expenseRatioBps'],
        'horizon_years': fund['horizonYears'],
        'objective': text(fund['objective']),
    }
    columns = ', '.join(row)
    values = ', '.join(str(v) for v in row.values())
    print(f"INSERT INTO {table_name} ({columns}) VALUES ({values});")
