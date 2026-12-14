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
	"testing"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/frontend/genproto"
)

func fund(class string, risk, bps int32) *pb.Fund {
	return &pb.Fund{AssetClass: class, RiskLevel: risk, ExpenseRatioBps: bps}
}

func TestProfileOfWeightsByAmount(t *testing.T) {
	p := profileOf([]holding{
		{fund("Equity", 6, 80), 7500},
		{fund("Fixed income", 2, 20), 2500},
	})
	if p.RiskLevel != 5 {
		t.Errorf("risk level = %d, want 5", p.RiskLevel)
	}
	if got := renderPercent(p.ExpenseRatioBps); got != "0.65%" {
		t.Errorf("expense ratio = %s, want 0.65%%", got)
	}
	if len(p.Mix) != 2 || p.Mix[0] != (classShare{"Equity", 75}) || p.Mix[1] != (classShare{"Fixed income", 25}) {
		t.Errorf("mix = %v", p.Mix)
	}
}

func TestProfileOfMixAddsUpTo100(t *testing.T) {
	p := profileOf([]holding{{fund("A", 1, 1), 1}, {fund("B", 1, 1), 1}, {fund("C", 1, 1), 1}, {fund("A", 1, 1), 1}, {fund("D", 1, 1), 3}})
	total := 0
	for _, c := range p.Mix {
		total += c.Percent
	}
	if total != 100 || len(p.Mix) != 4 {
		t.Errorf("mix = %v, adds up to %d", p.Mix, total)
	}
}

func TestProfileOfEmptyProposal(t *testing.T) {
	if p := profileOf(nil); len(p.Mix) != 0 || p.RiskLevel != 0 {
		t.Errorf("profile of nothing = %v", p)
	}
}

func TestRenderMoney(t *testing.T) {
	tests := []struct {
		m    pb.Money
		want string
	}{
		{pb.Money{CurrencyCode: "USD", Units: 1}, "$1.00"},
		{pb.Money{CurrencyCode: "USD", Units: 999, Nanos: 990000000}, "$999.99"},
		{pb.Money{CurrencyCode: "EUR", Units: 12345, Nanos: 50000000}, "€12,345.05"},
		{pb.Money{CurrencyCode: "GBP", Units: 1234567}, "£1,234,567.00"},
	}
	for _, tc := range tests {
		if got := renderMoney(tc.m); got != tc.want {
			t.Errorf("renderMoney = %s, want %s", got, tc.want)
		}
	}
}

func TestRenderDate(t *testing.T) {
	if got := renderDate("2026-12-15"); got != "Tuesday, December 15, 2026" {
		t.Errorf("renderDate = %s", got)
	}
}
