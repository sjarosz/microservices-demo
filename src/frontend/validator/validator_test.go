// Copyright 2024 Google LLC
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

package validator

import (
	"strings"
	"testing"
)

func validOrder() PlaceOrderPayload {
	return PlaceOrderPayload{
		Email:            "test@example.com",
		StreetAddress:    "12345 example street",
		ZipCode:          10004,
		City:             "New York",
		State:            "New York",
		Country:          "United States",
		AccountHolder:    "Alex Morgan",
		RoutingNumber:    "110000000",
		AccountNumber:    "000123456789",
		AccountType:      "checking",
		RiskAcknowledged: true,
	}
}

func TestPlaceOrderPassesValidation(t *testing.T) {
	payload := validOrder()
	if err := payload.Validate(); err != nil {
		t.Errorf("want validation on %v, got %v", payload, err)
	}
}

func TestPlaceOrderFailsValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*PlaceOrderPayload)
	}{
		{"invalid email", func(p *PlaceOrderPayload) { p.Email = "test@example" }},
		{"invalid address (too long)", func(p *PlaceOrderPayload) { p.StreetAddress = strings.Repeat("x", 513) }},
		{"invalid zip code", func(p *PlaceOrderPayload) { p.ZipCode = 0 }},
		{"invalid city", func(p *PlaceOrderPayload) { p.City = "" }},
		{"invalid state", func(p *PlaceOrderPayload) { p.State = "" }},
		{"invalid country", func(p *PlaceOrderPayload) { p.Country = "" }},
		{"no account holder", func(p *PlaceOrderPayload) { p.AccountHolder = "" }},
		{"routing number too short", func(p *PlaceOrderPayload) { p.RoutingNumber = "11000000" }},
		{"routing number with letters", func(p *PlaceOrderPayload) { p.RoutingNumber = "11000000A" }},
		{"account number too short", func(p *PlaceOrderPayload) { p.AccountNumber = "123" }},
		{"account number too long", func(p *PlaceOrderPayload) { p.AccountNumber = strings.Repeat("1", 18) }},
		{"unknown account type", func(p *PlaceOrderPayload) { p.AccountType = "credit" }},
		{"risk not acknowledged", func(p *PlaceOrderPayload) { p.RiskAcknowledged = false }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := validOrder()
			tt.change(&payload)
			if err := payload.Validate(); err == nil {
				t.Errorf("want a validation error on %v", payload)
			}
		})
	}
}

func TestAddToProposalPassesValidation(t *testing.T) {
	for _, shares := range []uint64{1, 10000} {
		payload := AddToProposalPayload{Shares: shares, FundID: "CIGEQ"}
		if err := payload.Validate(); err != nil {
			t.Errorf("want validation on %v, got %v", payload, err)
		}
	}
}

func TestAddToProposalFailsValidation(t *testing.T) {
	for _, payload := range []AddToProposalPayload{{0, "CIGEQ"}, {10001, "CIGEQ"}, {1, ""}, {0, ""}} {
		if err := payload.Validate(); err == nil {
			t.Errorf("want a validation error on %v", payload)
		}
	}
}

func TestSetCurrencyPassesValidation(t *testing.T) {
	tests := []struct {
		name     string
		currency string
	}{
		{"valid currency (EUR)", "EUR"},
		{"valid currency (USD)", "USD"},
		{"valid currency (JPY)", "JPY"},
		{"valid currency (GBP)", "GBP"},
		{"valid currency (TRY)", "TRY"},
		{"valid currency (CAD)", "CAD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := SetCurrencyPayload{Currency: tt.currency}
			if err := payload.Validate(); err != nil {
				t.Errorf("want validation on %v, got %v", payload, err)
			}
		})
	}
}

func TestSetCurrencyFailsValidation(t *testing.T) {
	tests := []struct {
		name     string
		currency string
	}{
		{"invalid currency", "ABC"},
		{"invalid currency (symbol)", "$"},
		{"invalid (no currency)", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := SetCurrencyPayload{Currency: tt.currency}
			if err := payload.Validate(); err == nil {
				t.Errorf("want validation on %v, got %v", payload, err)
			}
		})
	}
}
