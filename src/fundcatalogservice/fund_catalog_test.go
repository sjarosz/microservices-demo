// Copyright 2023 Google LLC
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
	"context"
	"os"
	"testing"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/fundcatalogservice/genproto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	mockFundCatalog *fundCatalog
)

func TestMain(m *testing.M) {
	mockFundCatalog = &fundCatalog{
		catalog: pb.ListFundsResponse{
			Funds: []*pb.Fund{},
		},
	}

	mockFundCatalog.catalog.Funds = append(mockFundCatalog.catalog.Funds, &pb.Fund{
		Id:   "abc001",
		Name: "Fund Alpha One",
	})
	mockFundCatalog.catalog.Funds = append(mockFundCatalog.catalog.Funds, &pb.Fund{
		Id:   "abc002",
		Name: "Fund Delta",
	})
	mockFundCatalog.catalog.Funds = append(mockFundCatalog.catalog.Funds, &pb.Fund{
		Id:   "abc003",
		Name: "Fund Alpha Two",
	})
	mockFundCatalog.catalog.Funds = append(mockFundCatalog.catalog.Funds, &pb.Fund{
		Id:   "abc004",
		Name: "Fund Gamma",
	})

	os.Exit(m.Run())
}

func TestGetFundExists(t *testing.T) {
	fund, err := mockFundCatalog.GetFund(context.Background(),
		&pb.GetFundRequest{Id: "abc003"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fund.Name, "Fund Alpha Two"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestGetFundNotFound(t *testing.T) {
	_, err := mockFundCatalog.GetFund(context.Background(),
		&pb.GetFundRequest{Id: "abc005"},
	)
	if got, want := status.Code(err), codes.NotFound; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestListFunds(t *testing.T) {
	funds, err := mockFundCatalog.ListFunds(context.Background(),
		&pb.Empty{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(funds.Funds), 4; got != want {
		t.Errorf("got %d, want %d", got, want)
	}
}

func TestSearchFunds(t *testing.T) {
	funds, err := mockFundCatalog.SearchFunds(context.Background(),
		&pb.SearchFundsRequest{Query: "alpha"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(funds.Results), 2; got != want {
		t.Errorf("got %d, want %d", got, want)
	}
}

// TestFundsFile checks the catalog that ships with the service.
func TestFundsFile(t *testing.T) {
	var catalog pb.ListFundsResponse
	if err := loadCatalogFromLocalFile(&catalog); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range catalog.Funds {
		if seen[f.Id] {
			t.Errorf("duplicate fund ID %s", f.Id)
		}
		seen[f.Id] = true
		if f.Name == "" || f.Ticker == "" || f.AssetClass == "" || f.Region == "" || f.Objective == "" || f.Picture == "" {
			t.Errorf("%s: a text field is empty", f.Id)
		}
		if f.RiskLevel < 1 || f.RiskLevel > 7 {
			t.Errorf("%s: risk level %d is not from 1 to 7", f.Id, f.RiskLevel)
		}
		if f.GetNavUsd().GetUnits() < 1 {
			t.Errorf("%s: NAV is below one dollar", f.Id)
		}
		total := int32(0)
		for _, a := range f.Allocation {
			total += a.Percent
		}
		if total != 100 {
			t.Errorf("%s: allocation adds up to %d percent", f.Id, total)
		}
	}
}
