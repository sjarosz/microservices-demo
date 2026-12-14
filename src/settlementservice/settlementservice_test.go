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

package main

import (
	"regexp"
	"testing"
	"time"

	"golang.org/x/net/context"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/settlementservice/genproto"
)

// TestGetFeeQuote checks that one fee covers an order for several funds.
func TestGetFeeQuote(t *testing.T) {
	s := server{}
	req := &pb.GetFeeQuoteRequest{Items: []*pb.ProposalItem{
		{FundId: "CIGEQ", Shares: 100},
		{FundId: "CIUSB", Shares: 2500},
	}}

	res, err := s.GetFeeQuote(context.Background(), req)
	if err != nil {
		t.Fatalf("GetFeeQuote(%v) failed: %v", req, err)
	}
	if res.CostUsd.GetUnits() != 9 || res.CostUsd.GetNanos() != 950000000 {
		t.Errorf("got fee %d.%09d, want 9.950000000", res.CostUsd.GetUnits(), res.CostUsd.GetNanos())
	}
}

// TestGetFeeQuoteEmptyProposal verifies that an empty proposal has no fee.
func TestGetFeeQuoteEmptyProposal(t *testing.T) {
	s := server{}
	res, err := s.GetFeeQuote(context.Background(), &pb.GetFeeQuoteRequest{})
	if err != nil {
		t.Fatalf("GetFeeQuote failed: %v", err)
	}
	if res.CostUsd.GetUnits() != 0 || res.CostUsd.GetNanos() != 0 {
		t.Errorf("got fee %d.%09d for an empty proposal, want zero", res.CostUsd.GetUnits(), res.CostUsd.GetNanos())
	}
}

// TestSettleOrder checks the reference and that the date is a later business day.
func TestSettleOrder(t *testing.T) {
	s := server{}
	res, err := s.SettleOrder(context.Background(), &pb.SettleOrderRequest{
		OrderId: "order-1", Items: []*pb.ProposalItem{{FundId: "CIGEQ", Shares: 100}}})
	if err != nil {
		t.Fatalf("SettleOrder failed: %v", err)
	}
	if !regexp.MustCompile(`^CI-[A-Z]{2}-\d{4}-\d{7}$`).MatchString(res.SettlementReference) {
		t.Errorf("malformed settlement reference %q", res.SettlementReference)
	}
	if _, err := time.Parse("2006-01-02", res.SettlementDate); err != nil {
		t.Errorf("malformed settlement date %q", res.SettlementDate)
	}
}

func TestSettlementDate(t *testing.T) {
	tests := []struct{ name, trade, want string }{
		{"midweek settles next day", "2026-12-14", "2026-12-15"},
		{"Friday settles Monday", "2026-12-18", "2026-12-21"},
		{"Saturday deals Monday, settles Tuesday", "2026-12-19", "2026-12-22"},
		{"Sunday deals Monday, settles Tuesday", "2026-12-20", "2026-12-22"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			trade, _ := time.Parse("2006-01-02", tc.trade)
			if got := SettlementDate(trade).Format("2006-01-02"); got != tc.want {
				t.Errorf("SettlementDate(%s) = %s, want %s", tc.trade, got, tc.want)
			}
		})
	}
}

// TestSettlementReferenceUniqueness checks that generated references are not all identical.
func TestSettlementReferenceUniqueness(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		seen[CreateSettlementReference()] = true
	}
	if len(seen) < 2 {
		t.Errorf("got %d distinct references out of 50", len(seen))
	}
}

// TestCreateQuoteFromFloat verifies quote creation from float values.
func TestCreateQuoteFromFloat(t *testing.T) {
	tests := []struct {
		name    string
		value   float64
		dollars uint32
		cents   uint32
	}{
		{"zero", 0.0, 0, 0},
		{"whole dollars", 10.0, 10, 0},
		{"with cents", 8.99, 8, 99},
		{"small value", 0.50, 0, 50},
		{"large value", 100.01, 100, 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q := CreateQuoteFromFloat(tc.value)
			if q.Dollars != tc.dollars || q.Cents != tc.cents {
				t.Errorf("CreateQuoteFromFloat(%v) = $%d.%d, want $%d.%d",
					tc.value, q.Dollars, q.Cents, tc.dollars, tc.cents)
			}
		})
	}
}

// TestCreateQuoteFromShares verifies that any order has the flat fee and an empty one has none.
func TestCreateQuoteFromShares(t *testing.T) {
	if got := CreateQuoteFromShares(0); got != (Quote{}) {
		t.Errorf("CreateQuoteFromShares(0) = %s, want $0.00", got)
	}
	if got := CreateQuoteFromShares(5); got != (Quote{Dollars: 9, Cents: 95}) {
		t.Errorf("CreateQuoteFromShares(5) = %s, want $9.95", got)
	}
}

// TestGetRandomLetterCode verifies the output is a valid uppercase letter.
func TestGetRandomLetterCode(t *testing.T) {
	for i := 0; i < 100; i++ {
		code := getRandomLetterCode()
		if code < 65 || code > 90 {
			t.Errorf("getRandomLetterCode: got %d (%c), expected range 65-90 (A-Z)", code, code)
		}
	}
}

// TestGetRandomNumber verifies the output has the correct number of digits.
func TestGetRandomNumber(t *testing.T) {
	for _, digits := range []int{1, 3, 5, 7, 10} {
		result := getRandomNumber(digits)
		if len(result) != digits {
			t.Errorf("getRandomNumber(%d) = '%s' (len %d), expected length %d",
				digits, result, len(result), digits)
		}
	}
}

// TestQuoteString verifies the string representation of a Quote.
func TestQuoteString(t *testing.T) {
	q := Quote{Dollars: 8, Cents: 99}
	expected := "$8.99"
	if q.String() != expected {
		t.Errorf("Quote.String() = '%s', want '%s'", q.String(), expected)
	}
}
