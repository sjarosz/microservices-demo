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
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/frontend/genproto"
)

// These tests guard what a BFF relies on. See CORE_CHANGES.md.

func usd(units int64, nanos int32) *pb.Money {
	return &pb.Money{CurrencyCode: "USD", Units: units, Nanos: nanos}
}

func TestReportOrder(t *testing.T) {
	w := httptest.NewRecorder()
	reportOrder(w, &pb.OrderResult{
		OrderId: "o-1", SettlementReference: "CI-AB-1234-1234567", SettlementDate: "2026-12-15",
		DealingFee:    usd(9, 950000000),
		ClientAddress: &pb.Address{StreetAddress: "100 Example Avenue"},
		Items:         []*pb.OrderItem{{Item: &pb.ProposalItem{FundId: "CIGEQ", Shares: 150}, Nav: usd(84, 370000000)}},
	}, usd(12665, 450000000))
	got, err := base64.RawURLEncoding.DecodeString(w.Header().Get(orderReportHeader))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"order_id":"o-1","settlement_reference":"CI-AB-1234-1234567","settlement_date":"2026-12-15",` +
		`"currency":"USD","dealing_fee":"9.95","total":"12665.45",` +
		`"items":[{"fund_id":"CIGEQ","shares":150,"nav":"84.37"}]}`
	if string(got) != want {
		t.Errorf("report = %s\nwant     %s", got, want)
	}
}

func TestPagesHaveTheirSlots(t *testing.T) {
	fund := &pb.Fund{Id: "CIGEQ", Name: "Global Equity Fund"}
	pages := []struct {
		template string
		slots    []string
		data     map[string]interface{}
	}{
		{"proposal", []string{"header-nav", "proposal-summary", "invest-form"}, map[string]interface{}{
			"items": []struct {
				Item        *pb.Fund
				Shares      int32
				Nav, Amount *pb.Money
			}{{fund, 1, usd(84, 0), usd(84, 0)}},
			"invested": *usd(84, 0), "dealing_fee": usd(9, 0), "total_cost": *usd(93, 0), "profile": profile{},
		}},
		{"order", []string{"header-nav", "confirmation"}, map[string]interface{}{
			"order": &pb.OrderResult{DealingFee: usd(9, 0)}, "total_paid": usd(93, 0),
		}},
	}
	for _, p := range pages {
		var page bytes.Buffer
		if err := templates.ExecuteTemplate(&page, p.template, p.data); err != nil {
			t.Fatalf("%s: %v", p.template, err)
		}
		for _, slot := range p.slots {
			if n := strings.Count(page.String(), `data-slot="`+slot+`"`); n != 1 {
				t.Errorf("%s has slot %q %d times, want once", p.template, slot, n)
			}
		}
	}
}

func errorPage(err error, code int) string {
	log := logrus.New()
	log.Out = &bytes.Buffer{}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r = r.WithContext(context.WithValue(r.Context(), ctxKeyRequestID{}, "req-42"))
	w := httptest.NewRecorder()
	renderHTTPError(log, r, w, err, code)
	return w.Body.String()
}

func TestErrorPageHidesInternals(t *testing.T) {
	page := errorPage(errors.Wrap(errors.New("dial tcp 10.0.0.7:3550"), "could not retrieve funds"), http.StatusInternalServerError)
	for _, leak := range []string{"10.0.0.7", "could not retrieve funds", ".go:"} {
		if strings.Contains(page, leak) {
			t.Errorf("the page shows %q", leak)
		}
	}
	if !strings.Contains(page, "req-42") {
		t.Error("the page has no request number")
	}
}

func TestErrorPageSaysWhatToCorrect(t *testing.T) {
	refused := status.Error(codes.InvalidArgument, "the routing number is not valid.")
	page := errorPage(errors.Wrap(refused, "failed to complete the order"), http.StatusUnprocessableEntity)
	if !strings.Contains(page, "the routing number is not valid.") {
		t.Error("the page does not say what was wrong")
	}
	for _, leak := range []string{".go:", "rpc error"} {
		if strings.Contains(page, leak) {
			t.Errorf("the page shows %q", leak)
		}
	}
}
