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
	"fmt"
	"net"
	"os"
	"time"

	"cloud.google.com/go/profiler"
	"github.com/google/uuid"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/status"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/investmentservice/genproto"
	money "github.com/GoogleCloudPlatform/microservices-demo/src/investmentservice/money"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

const (
	listenPort  = "5050"
	usdCurrency = "USD"
)

var log *logrus.Logger

func init() {
	log = logrus.New()
	log.Level = logrus.DebugLevel
	log.Formatter = &logrus.JSONFormatter{
		FieldMap: logrus.FieldMap{
			logrus.FieldKeyTime:  "timestamp",
			logrus.FieldKeyLevel: "severity",
			logrus.FieldKeyMsg:   "message",
		},
		TimestampFormat: time.RFC3339Nano,
	}
	log.Out = os.Stdout
}

type investmentService struct {
	pb.UnimplementedInvestmentServiceServer

	fundCatalogSvcAddr string
	fundCatalogSvcConn *grpc.ClientConn

	proposalSvcAddr string
	proposalSvcConn *grpc.ClientConn

	currencySvcAddr string
	currencySvcConn *grpc.ClientConn

	settlementSvcAddr string
	settlementSvcConn *grpc.ClientConn

	notificationSvcAddr string
	notificationSvcConn *grpc.ClientConn

	fundingSvcAddr string
	fundingSvcConn *grpc.ClientConn
}

func main() {
	ctx := context.Background()
	if os.Getenv("ENABLE_TRACING") == "1" {
		log.Info("Tracing enabled.")
		initTracing()

	} else {
		log.Info("Tracing disabled.")
	}

	if os.Getenv("ENABLE_PROFILER") == "1" {
		log.Info("Profiling enabled.")
		go initProfiling("investmentservice", "1.0.0")
	} else {
		log.Info("Profiling disabled.")
	}

	port := listenPort
	if os.Getenv("PORT") != "" {
		port = os.Getenv("PORT")
	}

	svc := new(investmentService)
	mustMapEnv(&svc.settlementSvcAddr, "SETTLEMENT_SERVICE_ADDR")
	mustMapEnv(&svc.fundCatalogSvcAddr, "FUND_CATALOG_SERVICE_ADDR")
	mustMapEnv(&svc.proposalSvcAddr, "PROPOSAL_SERVICE_ADDR")
	mustMapEnv(&svc.currencySvcAddr, "CURRENCY_SERVICE_ADDR")
	mustMapEnv(&svc.notificationSvcAddr, "NOTIFICATION_SERVICE_ADDR")
	mustMapEnv(&svc.fundingSvcAddr, "FUNDING_SERVICE_ADDR")

	mustConnGRPC(ctx, &svc.settlementSvcConn, svc.settlementSvcAddr)
	mustConnGRPC(ctx, &svc.fundCatalogSvcConn, svc.fundCatalogSvcAddr)
	mustConnGRPC(ctx, &svc.proposalSvcConn, svc.proposalSvcAddr)
	mustConnGRPC(ctx, &svc.currencySvcConn, svc.currencySvcAddr)
	mustConnGRPC(ctx, &svc.notificationSvcConn, svc.notificationSvcAddr)
	mustConnGRPC(ctx, &svc.fundingSvcConn, svc.fundingSvcAddr)

	log.Infof("service config: %+v", svc)

	lis, err := net.Listen("tcp", fmt.Sprintf(":%s", port))
	if err != nil {
		log.Fatal(err)
	}

	var srv *grpc.Server

	// Propagate trace context always
	otel.SetTextMapPropagator(
		propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{}, propagation.Baggage{}))
	srv = grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
	)

	pb.RegisterInvestmentServiceServer(srv, svc)
	healthcheck := health.NewServer()
	healthpb.RegisterHealthServer(srv, healthcheck)
	log.Infof("starting to listen on tcp: %q", lis.Addr().String())
	err = srv.Serve(lis)
	log.Fatal(err)
}

func initStats() {
	//TODO(arbrown) Implement OpenTelemetry stats
}

func initTracing() {
	var (
		collectorAddr string
		collectorConn *grpc.ClientConn
	)

	ctx := context.Background()
	ctx, cancel := context.WithTimeout(ctx, time.Second*3)
	defer cancel()

	mustMapEnv(&collectorAddr, "COLLECTOR_SERVICE_ADDR")
	mustConnGRPC(ctx, &collectorConn, collectorAddr)

	exporter, err := otlptracegrpc.New(
		ctx,
		otlptracegrpc.WithGRPCConn(collectorConn))
	if err != nil {
		log.Warnf("warn: Failed to create trace exporter: %v", err)
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithSampler(sdktrace.AlwaysSample()))
	otel.SetTracerProvider(tp)

}

func initProfiling(service, version string) {
	// TODO(ahmetb) this method is duplicated in other microservices using Go
	// since they are not sharing packages.
	for i := 1; i <= 3; i++ {
		if err := profiler.Start(profiler.Config{
			Service:        service,
			ServiceVersion: version,
			// ProjectID must be set if not running on GCP.
			// ProjectID: "my-project",
		}); err != nil {
			log.Warnf("failed to start profiler: %+v", err)
		} else {
			log.Info("started Stackdriver profiler")
			return
		}
		d := time.Second * 10 * time.Duration(i)
		log.Infof("sleeping %v to retry initializing Stackdriver profiler", d)
		time.Sleep(d)
	}
	log.Warn("could not initialize Stackdriver profiler after retrying, giving up")
}

func mustMapEnv(target *string, envKey string) {
	v := os.Getenv(envKey)
	if v == "" {
		panic(fmt.Sprintf("environment variable %q not set", envKey))
	}
	*target = v
}

func mustConnGRPC(ctx context.Context, conn **grpc.ClientConn, addr string) {
	var err error
	_, cancel := context.WithTimeout(ctx, time.Second*3)
	defer cancel()
	*conn, err = grpc.NewClient(addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()))
	if err != nil {
		panic(errors.Wrapf(err, "grpc: failed to connect %s", addr))
	}
}

func (cs *investmentService) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

func (cs *investmentService) Watch(req *healthpb.HealthCheckRequest, ws healthpb.Health_WatchServer) error {
	return status.Errorf(codes.Unimplemented, "health check via Watch not implemented")
}

func (cs *investmentService) PlaceOrder(ctx context.Context, req *pb.PlaceOrderRequest) (*pb.PlaceOrderResponse, error) {
	log.Infof("[PlaceOrder] user_id=%q user_currency=%q", req.UserId, req.UserCurrency)

	orderID, err := uuid.NewUUID()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to generate order uuid")
	}

	prep, err := cs.prepareOrderItemsAndFeeFromProposal(ctx, req.UserId, req.UserCurrency)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if len(prep.orderItems) == 0 {
		return nil, status.Error(codes.FailedPrecondition, "the proposal has no funds in it")
	}

	total := pb.Money{CurrencyCode: req.UserCurrency,
		Units: 0,
		Nanos: 0}
	total = money.Must(money.Sum(total, *prep.feeLocalized))
	for _, it := range prep.orderItems {
		amount := money.MultiplySlow(*it.Nav, uint32(it.GetItem().GetShares()))
		total = money.Must(money.Sum(total, amount))
	}

	txID, err := cs.debitAccount(ctx, &total, req.BankAccount)
	if err != nil {
		// Keep the funding service's code, so the caller can tell a refused account from a failure.
		return nil, status.Errorf(status.Code(err), "failed to debit the bank account: %s", status.Convert(err).Message())
	}
	log.Infof("funding received (transaction_id: %s)", txID)

	settlement, err := cs.settleOrder(ctx, orderID.String(), prep.proposalItems)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "settlement error: %+v", err)
	}

	_ = cs.emptyUserProposal(ctx, req.UserId)

	orderResult := &pb.OrderResult{
		OrderId:             orderID.String(),
		SettlementReference: settlement.GetSettlementReference(),
		SettlementDate:      settlement.GetSettlementDate(),
		DealingFee:          prep.feeLocalized,
		ClientAddress:       req.Address,
		Items:               prep.orderItems,
	}

	if err := cs.sendOrderConfirmation(ctx, req.Email, orderResult); err != nil {
		log.Warnf("failed to send order confirmation to %q: %+v", req.Email, err)
	} else {
		log.Infof("order confirmation email sent to %q", req.Email)
	}
	resp := &pb.PlaceOrderResponse{Order: orderResult}
	return resp, nil
}

type orderPrep struct {
	orderItems    []*pb.OrderItem
	proposalItems []*pb.ProposalItem
	feeLocalized  *pb.Money
}

func (cs *investmentService) prepareOrderItemsAndFeeFromProposal(ctx context.Context, userID, userCurrency string) (orderPrep, error) {
	var out orderPrep
	proposalItems, err := cs.getUserProposal(ctx, userID)
	if err != nil {
		return out, fmt.Errorf("proposal failure: %+v", err)
	}
	orderItems, err := cs.prepOrderItems(ctx, proposalItems, userCurrency)
	if err != nil {
		return out, fmt.Errorf("failed to prepare order: %+v", err)
	}
	feeUSD, err := cs.quoteFee(ctx, proposalItems)
	if err != nil {
		return out, fmt.Errorf("dealing fee quote failure: %+v", err)
	}
	fee, err := cs.convertCurrency(ctx, feeUSD, userCurrency)
	if err != nil {
		return out, fmt.Errorf("failed to convert dealing fee to currency: %+v", err)
	}

	out.feeLocalized = fee
	out.proposalItems = proposalItems
	out.orderItems = orderItems
	return out, nil
}

func (cs *investmentService) quoteFee(ctx context.Context, items []*pb.ProposalItem) (*pb.Money, error) {
	quote, err := pb.NewSettlementServiceClient(cs.settlementSvcConn).
		GetFeeQuote(ctx, &pb.GetFeeQuoteRequest{Items: items})
	if err != nil {
		return nil, fmt.Errorf("failed to get dealing fee: %+v", err)
	}
	return quote.GetCostUsd(), nil
}

func (cs *investmentService) getUserProposal(ctx context.Context, userID string) ([]*pb.ProposalItem, error) {
	proposal, err := pb.NewProposalServiceClient(cs.proposalSvcConn).GetProposal(ctx, &pb.GetProposalRequest{UserId: userID})
	if err != nil {
		return nil, fmt.Errorf("failed to get user proposal while placing the order: %+v", err)
	}
	return proposal.GetItems(), nil
}

func (cs *investmentService) emptyUserProposal(ctx context.Context, userID string) error {
	if _, err := pb.NewProposalServiceClient(cs.proposalSvcConn).EmptyProposal(ctx, &pb.EmptyProposalRequest{UserId: userID}); err != nil {
		return fmt.Errorf("failed to empty user proposal while placing the order: %+v", err)
	}
	return nil
}

func (cs *investmentService) prepOrderItems(ctx context.Context, items []*pb.ProposalItem, userCurrency string) ([]*pb.OrderItem, error) {
	out := make([]*pb.OrderItem, len(items))
	cl := pb.NewFundCatalogServiceClient(cs.fundCatalogSvcConn)

	for i, item := range items {
		fund, err := cl.GetFund(ctx, &pb.GetFundRequest{Id: item.GetFundId()})
		if err != nil {
			return nil, fmt.Errorf("failed to get fund %q", item.GetFundId())
		}
		nav, err := cs.convertCurrency(ctx, fund.GetNavUsd(), userCurrency)
		if err != nil {
			return nil, fmt.Errorf("failed to convert NAV of %q to %s", item.GetFundId(), userCurrency)
		}
		out[i] = &pb.OrderItem{
			Item: item,
			Nav:  nav}
	}
	return out, nil
}

func (cs *investmentService) convertCurrency(ctx context.Context, from *pb.Money, toCurrency string) (*pb.Money, error) {
	result, err := pb.NewCurrencyServiceClient(cs.currencySvcConn).Convert(context.TODO(), &pb.CurrencyConversionRequest{
		From:   from,
		ToCode: toCurrency})
	if err != nil {
		return nil, fmt.Errorf("failed to convert currency: %+v", err)
	}
	return result, err
}

func (cs *investmentService) debitAccount(ctx context.Context, amount *pb.Money, account *pb.BankAccount) (string, error) {
	resp, err := pb.NewFundingServiceClient(cs.fundingSvcConn).DebitAccount(ctx, &pb.DebitAccountRequest{
		Amount:      amount,
		BankAccount: account})
	if err != nil {
		return "", err
	}
	return resp.GetTransactionId(), nil
}

func (cs *investmentService) sendOrderConfirmation(ctx context.Context, email string, order *pb.OrderResult) error {
	_, err := pb.NewNotificationServiceClient(cs.notificationSvcConn).SendOrderConfirmation(ctx, &pb.SendOrderConfirmationRequest{
		Email: email,
		Order: order})
	return err
}

func (cs *investmentService) settleOrder(ctx context.Context, orderID string, items []*pb.ProposalItem) (*pb.SettleOrderResponse, error) {
	resp, err := pb.NewSettlementServiceClient(cs.settlementSvcConn).SettleOrder(ctx, &pb.SettleOrderRequest{
		OrderId: orderID,
		Items:   items})
	if err != nil {
		return nil, fmt.Errorf("settlement failed: %+v", err)
	}
	return resp, nil
}
