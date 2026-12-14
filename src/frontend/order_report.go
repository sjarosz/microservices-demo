// Copyright 2026 Google LLC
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

package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/frontend/genproto"
)

// orderReportHeader tells a BFF in front of this service about an order that went through. The BFF reads it and
// removes it. It is base64url-encoded JSON and holds only what the confirmation page is about: no bank or
// contact details.
const orderReportHeader = "X-Order-Report"

type orderReport struct {
	OrderID             string            `json:"order_id"`
	SettlementReference string            `json:"settlement_reference"`
	SettlementDate      string            `json:"settlement_date"`
	Currency            string            `json:"currency"`
	DealingFee          string            `json:"dealing_fee"`
	Total               string            `json:"total"`
	Items               []orderReportItem `json:"items"`
}

type orderReportItem struct {
	FundID string `json:"fund_id"`
	Shares int32  `json:"shares"`
	Nav    string `json:"nav"`
}

// reportOrder must run before the page is written.
func reportOrder(w http.ResponseWriter, order *pb.OrderResult, total *pb.Money) {
	report := orderReport{
		OrderID:             order.GetOrderId(),
		SettlementReference: order.GetSettlementReference(),
		SettlementDate:      order.GetSettlementDate(),
		Currency:            total.GetCurrencyCode(),
		DealingFee:          decimal(order.GetDealingFee()),
		Total:               decimal(total),
	}
	for _, it := range order.GetItems() {
		report.Items = append(report.Items, orderReportItem{
			FundID: it.GetItem().GetFundId(),
			Shares: it.GetItem().GetShares(),
			Nav:    decimal(it.GetNav()),
		})
	}
	body, err := json.Marshal(report)
	if err != nil {
		return
	}
	w.Header().Set(orderReportHeader, base64.RawURLEncoding.EncodeToString(body))
}

// decimal writes an amount as a plain number with two decimals, such as "15164.45".
func decimal(m *pb.Money) string {
	return fmt.Sprintf("%d.%02d", m.GetUnits(), m.GetNanos()/10000000)
}
