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
	"context"
	"time"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/frontend/genproto"

	"github.com/pkg/errors"
)

const (
	avoidNoopCurrencyConversionRPC = false
)

func (fe *frontendServer) getCurrencies(ctx context.Context) ([]string, error) {
	currs, err := pb.NewCurrencyServiceClient(fe.currencySvcConn).
		GetSupportedCurrencies(ctx, &pb.Empty{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range currs.CurrencyCodes {
		if _, ok := whitelistedCurrencies[c]; ok {
			out = append(out, c)
		}
	}
	return out, nil
}

func (fe *frontendServer) getFunds(ctx context.Context) ([]*pb.Fund, error) {
	resp, err := pb.NewFundCatalogServiceClient(fe.fundCatalogSvcConn).
		ListFunds(ctx, &pb.Empty{})
	return resp.GetFunds(), err
}

func (fe *frontendServer) getFund(ctx context.Context, id string) (*pb.Fund, error) {
	resp, err := pb.NewFundCatalogServiceClient(fe.fundCatalogSvcConn).
		GetFund(ctx, &pb.GetFundRequest{Id: id})
	return resp, err
}

func (fe *frontendServer) getProposal(ctx context.Context, userID string) ([]*pb.ProposalItem, error) {
	resp, err := pb.NewProposalServiceClient(fe.proposalSvcConn).GetProposal(ctx, &pb.GetProposalRequest{UserId: userID})
	return resp.GetItems(), err
}

func (fe *frontendServer) emptyProposal(ctx context.Context, userID string) error {
	_, err := pb.NewProposalServiceClient(fe.proposalSvcConn).EmptyProposal(ctx, &pb.EmptyProposalRequest{UserId: userID})
	return err
}

func (fe *frontendServer) insertProposal(ctx context.Context, userID, fundID string, shares int32) error {
	_, err := pb.NewProposalServiceClient(fe.proposalSvcConn).AddItem(ctx, &pb.AddItemRequest{
		UserId: userID,
		Item: &pb.ProposalItem{
			FundId: fundID,
			Shares: shares},
	})
	return err
}

func (fe *frontendServer) convertCurrency(ctx context.Context, money *pb.Money, currency string) (*pb.Money, error) {
	if avoidNoopCurrencyConversionRPC && money.GetCurrencyCode() == currency {
		return money, nil
	}
	return pb.NewCurrencyServiceClient(fe.currencySvcConn).
		Convert(ctx, &pb.CurrencyConversionRequest{
			From:   money,
			ToCode: currency})
}

func (fe *frontendServer) getDealingFee(ctx context.Context, items []*pb.ProposalItem, currency string) (*pb.Money, error) {
	quote, err := pb.NewSettlementServiceClient(fe.settlementSvcConn).GetFeeQuote(ctx,
		&pb.GetFeeQuoteRequest{Items: items})
	if err != nil {
		return nil, err
	}
	localized, err := fe.convertCurrency(ctx, quote.GetCostUsd(), currency)
	return localized, errors.Wrap(err, "failed to convert currency for the dealing fee")
}

func (fe *frontendServer) getRecommendations(ctx context.Context, userID string, fundIDs []string) ([]*pb.Fund, error) {
	resp, err := pb.NewRecommendationServiceClient(fe.recommendationSvcConn).ListRecommendations(ctx,
		&pb.ListRecommendationsRequest{UserId: userID, FundIds: fundIDs})
	if err != nil {
		return nil, err
	}
	out := make([]*pb.Fund, len(resp.GetFundIds()))
	for i, v := range resp.GetFundIds() {
		p, err := fe.getFund(ctx, v)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to get recommended fund info (#%s)", v)
		}
		out[i] = p
	}
	if len(out) > 4 {
		out = out[:4] // take only first four to fit the UI
	}
	return out, err
}

func (fe *frontendServer) getInsights(ctx context.Context, ctxKeys []string) ([]*pb.Insight, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Millisecond*100)
	defer cancel()

	resp, err := pb.NewInsightServiceClient(fe.insightSvcConn).GetInsights(ctx, &pb.InsightRequest{
		ContextKeys: ctxKeys,
	})
	return resp.GetInsights(), errors.Wrap(err, "failed to get insights")
}
