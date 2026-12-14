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
	"strings"
	"time"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/fundcatalogservice/genproto"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

type fundCatalog struct {
	pb.UnimplementedFundCatalogServiceServer
	catalog pb.ListFundsResponse
}

func (p *fundCatalog) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

func (p *fundCatalog) Watch(req *healthpb.HealthCheckRequest, ws healthpb.Health_WatchServer) error {
	return status.Errorf(codes.Unimplemented, "health check via Watch not implemented")
}

func (p *fundCatalog) ListFunds(context.Context, *pb.Empty) (*pb.ListFundsResponse, error) {
	time.Sleep(extraLatency)

	return &pb.ListFundsResponse{Funds: p.parseCatalog()}, nil
}

func (p *fundCatalog) GetFund(ctx context.Context, req *pb.GetFundRequest) (*pb.Fund, error) {
	time.Sleep(extraLatency)

	catalog := p.parseCatalog()
	for _, fund := range catalog {
		if req.Id == fund.Id {
			return fund, nil
		}
	}

	return nil, status.Errorf(codes.NotFound, "no fund with ID %s", req.Id)
}

func (p *fundCatalog) SearchFunds(ctx context.Context, req *pb.SearchFundsRequest) (*pb.SearchFundsResponse, error) {
	time.Sleep(extraLatency)

	var ps []*pb.Fund
	for _, fund := range p.parseCatalog() {
		text := strings.ToLower(strings.Join([]string{fund.Name, fund.Ticker, fund.Description,
			fund.Objective, fund.AssetClass, fund.Region}, "\n"))
		if strings.Contains(text, strings.ToLower(req.Query)) {
			ps = append(ps, fund)
		}
	}

	return &pb.SearchFundsResponse{Results: ps}, nil
}

func (p *fundCatalog) parseCatalog() []*pb.Fund {
	if reloadCatalog || len(p.catalog.Funds) == 0 {
		err := loadCatalog(&p.catalog)
		if err != nil {
			return []*pb.Fund{}
		}
	}

	return p.catalog.Funds
}
