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
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/frontend/genproto"
	"github.com/GoogleCloudPlatform/microservices-demo/src/frontend/money"
	"github.com/GoogleCloudPlatform/microservices-demo/src/frontend/validator"
)

type platformDetails struct {
	css      string
	provider string
}

var (
	frontendMessage  = strings.TrimSpace(os.Getenv("FRONTEND_MESSAGE"))
	brandName        = brandNameFromEnv()
	assistantEnabled = "true" == strings.ToLower(os.Getenv("ENABLE_ASSISTANT"))
	templates        = template.Must(template.New("").
				Funcs(template.FuncMap{
			"renderMoney":        renderMoney,
			"renderCurrencyLogo": renderCurrencyLogo,
			"renderPercent":      renderPercent,
			"renderDate":         renderDate,
			"riskLabel":          riskLabel,
			"riskScale":          func() []int32 { return []int32{1, 2, 3, 4, 5, 6, 7} },
		}).ParseGlob("templates/*.html"))
	plat platformDetails
)

var validEnvs = []string{"local", "gcp", "azure", "aws", "onprem", "alibaba"}

func (fe *frontendServer) homeHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	log.WithField("currency", currentCurrency(r)).Info("home")
	currencies, err := fe.getCurrencies(r.Context())
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve currencies"), http.StatusInternalServerError)
		return
	}
	funds, err := fe.getFunds(r.Context())
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve funds"), http.StatusInternalServerError)
		return
	}
	proposal, err := fe.getProposal(r.Context(), sessionID(r))
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve proposal"), http.StatusInternalServerError)
		return
	}

	type fundView struct {
		Item *pb.Fund
		Nav  *pb.Money
	}
	type assetClassView struct {
		Name  string
		Funds []fundView
	}
	// Group the funds by asset class, in the order the catalog lists them.
	var classes []*assetClassView
	byName := map[string]*assetClassView{}
	for _, p := range funds {
		nav, err := fe.convertCurrency(r.Context(), p.GetNavUsd(), currentCurrency(r))
		if err != nil {
			renderHTTPError(log, r, w, errors.Wrapf(err, "failed to do currency conversion for fund %s", p.GetId()), http.StatusInternalServerError)
			return
		}
		class := byName[p.GetAssetClass()]
		if class == nil {
			class = &assetClassView{Name: p.GetAssetClass()}
			byName[class.Name] = class
			classes = append(classes, class)
		}
		class.Funds = append(class.Funds, fundView{p, nav})
	}

	// Set ENV_PLATFORM (default to local if not set; use env var if set; otherwise detect GCP, which overrides env)_
	var env = os.Getenv("ENV_PLATFORM")
	// Only override from env variable if set + valid env
	if env == "" || stringinSlice(validEnvs, env) == false {
		fmt.Println("env platform is either empty or invalid")
		env = "local"
	}
	// Autodetect GCP
	addrs, err := net.LookupHost("metadata.google.internal.")
	if err == nil && len(addrs) >= 0 {
		log.Debugf("Detected Google metadata server: %v, setting ENV_PLATFORM to GCP.", addrs)
		env = "gcp"
	}

	log.Debugf("ENV_PLATFORM is: %s", env)
	plat = platformDetails{}
	plat.setPlatformDetails(strings.ToLower(env))

	if err := templates.ExecuteTemplate(w, "home", injectCommonTemplateData(r, map[string]interface{}{
		"show_currency": true,
		"currencies":    currencies,
		"asset_classes": classes,
		"fund_count":    len(funds),
		"proposal_size": proposalSize(proposal),
		"banner_color":  os.Getenv("BANNER_COLOR"), // illustrates canary deployments
		"insight":       fe.chooseInsight(r.Context(), []string{}, log),
	})); err != nil {
		log.Error(err)
	}
}

func (plat *platformDetails) setPlatformDetails(env string) {
	if env == "aws" {
		plat.provider = "AWS"
		plat.css = "aws-platform"
	} else if env == "onprem" {
		plat.provider = "On-Premises"
		plat.css = "onprem-platform"
	} else if env == "azure" {
		plat.provider = "Azure"
		plat.css = "azure-platform"
	} else if env == "gcp" {
		plat.provider = "Google Cloud"
		plat.css = "gcp-platform"
	} else if env == "alibaba" {
		plat.provider = "Alibaba Cloud"
		plat.css = "alibaba-platform"
	} else {
		plat.provider = "local"
		plat.css = "local"
	}
}

func (fe *frontendServer) fundHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	id := mux.Vars(r)["id"]
	if id == "" {
		renderHTTPError(log, r, w, errors.New("fund id not specified"), http.StatusBadRequest)
		return
	}
	log.WithField("id", id).WithField("currency", currentCurrency(r)).
		Debug("serving fund page")

	p, err := fe.getFund(r.Context(), id)
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve fund"), http.StatusInternalServerError)
		return
	}
	currencies, err := fe.getCurrencies(r.Context())
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve currencies"), http.StatusInternalServerError)
		return
	}

	proposal, err := fe.getProposal(r.Context(), sessionID(r))
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve proposal"), http.StatusInternalServerError)
		return
	}

	nav, err := fe.convertCurrency(r.Context(), p.GetNavUsd(), currentCurrency(r))
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to convert currency"), http.StatusInternalServerError)
		return
	}

	// ignores the error retrieving recommendations since it is not critical
	recommendations, err := fe.getRecommendations(r.Context(), sessionID(r), []string{id})
	if err != nil {
		log.WithField("error", err).Warn("failed to get fund recommendations")
	}

	fund := struct {
		Item *pb.Fund
		Nav  *pb.Money
	}{p, nav}

	if err := templates.ExecuteTemplate(w, "fund", injectCommonTemplateData(r, map[string]interface{}{
		"insight":         fe.chooseInsight(r.Context(), p.Categories, log),
		"show_currency":   true,
		"currencies":      currencies,
		"fund":            fund,
		"recommendations": recommendations,
		"proposal_size":   proposalSize(proposal),
	})); err != nil {
		log.Println(err)
	}
}

func (fe *frontendServer) addToProposalHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	shares, _ := strconv.ParseUint(r.FormValue("shares"), 10, 32)
	fundID := r.FormValue("fund_id")
	payload := validator.AddToProposalPayload{
		Shares: shares,
		FundID: fundID,
	}
	if err := payload.Validate(); err != nil {
		renderHTTPError(log, r, w, validator.ValidationErrorResponse(err), http.StatusUnprocessableEntity)
		return
	}
	log.WithField("fund", payload.FundID).WithField("shares", payload.Shares).Debug("adding to proposal")

	p, err := fe.getFund(r.Context(), payload.FundID)
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve fund"), http.StatusInternalServerError)
		return
	}

	if err := fe.insertProposal(r.Context(), sessionID(r), p.GetId(), int32(payload.Shares)); err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to add to proposal"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("location", baseUrl+"/proposal")
	w.WriteHeader(http.StatusFound)
}

func (fe *frontendServer) emptyProposalHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	log.Debug("emptying proposal")

	if err := fe.emptyProposal(r.Context(), sessionID(r)); err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to empty proposal"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("location", baseUrl+"/")
	w.WriteHeader(http.StatusFound)
}

func (fe *frontendServer) viewProposalHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	log.Debug("view user proposal")
	currencies, err := fe.getCurrencies(r.Context())
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve currencies"), http.StatusInternalServerError)
		return
	}
	proposal, err := fe.getProposal(r.Context(), sessionID(r))
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve proposal"), http.StatusInternalServerError)
		return
	}

	// ignores the error retrieving recommendations since it is not critical
	recommendations, err := fe.getRecommendations(r.Context(), sessionID(r), proposalIDs(proposal))
	if err != nil {
		log.WithField("error", err).Warn("failed to get fund recommendations")
	}

	fee, err := fe.getDealingFee(r.Context(), proposal, currentCurrency(r))
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to get the dealing fee"), http.StatusInternalServerError)
		return
	}

	type proposalItemView struct {
		Item   *pb.Fund
		Shares int32
		Nav    *pb.Money
		Amount *pb.Money
	}
	items := make([]proposalItemView, len(proposal))
	holdings := make([]holding, len(proposal))
	invested := pb.Money{CurrencyCode: currentCurrency(r)}
	for i, item := range proposal {
		p, err := fe.getFund(r.Context(), item.GetFundId())
		if err != nil {
			renderHTTPError(log, r, w, errors.Wrapf(err, "could not retrieve fund %s", item.GetFundId()), http.StatusInternalServerError)
			return
		}
		nav, err := fe.convertCurrency(r.Context(), p.GetNavUsd(), currentCurrency(r))
		if err != nil {
			renderHTTPError(log, r, w, errors.Wrapf(err, "could not convert currency for fund %s", item.GetFundId()), http.StatusInternalServerError)
			return
		}

		amount := money.MultiplySlow(*nav, uint32(item.GetShares()))
		items[i] = proposalItemView{
			Item:   p,
			Shares: item.GetShares(),
			Nav:    nav,
			Amount: &amount}
		holdings[i] = holding{fund: p, amount: toFloat(&amount)}
		invested = money.Must(money.Sum(invested, amount))
	}
	total := money.Must(money.Sum(invested, *fee))

	if err := templates.ExecuteTemplate(w, "proposal", injectCommonTemplateData(r, map[string]interface{}{
		"currencies":      currencies,
		"recommendations": recommendations,
		"proposal_size":   proposalSize(proposal),
		"dealing_fee":     fee,
		"show_currency":   true,
		"invested":        invested,
		"total_cost":      total,
		"items":           items,
		"profile":         profileOf(holdings),
	})); err != nil {
		log.Println(err)
	}
}

func (fe *frontendServer) placeOrderHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	log.Debug("placing order")

	var (
		email         = r.FormValue("email")
		streetAddress = r.FormValue("street_address")
		zipCode, _    = strconv.ParseInt(r.FormValue("zip_code"), 10, 32)
		city          = r.FormValue("city")
		state         = r.FormValue("state")
		country       = r.FormValue("country")
		accountHolder = r.FormValue("account_holder")
		routingNumber = r.FormValue("routing_number")
		accountNumber = r.FormValue("account_number")
		accountType   = r.FormValue("account_type")
	)

	payload := validator.PlaceOrderPayload{
		Email:            email,
		StreetAddress:    streetAddress,
		ZipCode:          zipCode,
		City:             city,
		State:            state,
		Country:          country,
		AccountHolder:    accountHolder,
		RoutingNumber:    routingNumber,
		AccountNumber:    accountNumber,
		AccountType:      accountType,
		RiskAcknowledged: r.FormValue("risk_acknowledged") == "yes",
	}
	if err := payload.Validate(); err != nil {
		renderHTTPError(log, r, w, validator.ValidationErrorResponse(err), http.StatusUnprocessableEntity)
		return
	}

	order, err := pb.NewInvestmentServiceClient(fe.investmentSvcConn).
		PlaceOrder(r.Context(), &pb.PlaceOrderRequest{
			Email: payload.Email,
			BankAccount: &pb.BankAccount{
				AccountHolder: payload.AccountHolder,
				RoutingNumber: payload.RoutingNumber,
				AccountNumber: payload.AccountNumber,
				AccountType:   payload.AccountType},
			UserId:       sessionID(r),
			UserCurrency: currentCurrency(r),
			Address: &pb.Address{
				StreetAddress: payload.StreetAddress,
				City:          payload.City,
				State:         payload.State,
				ZipCode:       int32(payload.ZipCode),
				Country:       payload.Country},
		})
	if err != nil {
		code := http.StatusInternalServerError
		switch status.Code(err) {
		case codes.InvalidArgument, codes.FailedPrecondition:
			code = http.StatusUnprocessableEntity // the client can correct it
		}
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to complete the order"), code)
		return
	}
	log.WithField("order", order.GetOrder().GetOrderId()).Info("order placed")

	recommendations, _ := fe.getRecommendations(r.Context(), sessionID(r), nil)

	totalPaid := *order.GetOrder().GetDealingFee()
	for _, v := range order.GetOrder().GetItems() {
		amount := money.MultiplySlow(*v.GetNav(), uint32(v.GetItem().GetShares()))
		totalPaid = money.Must(money.Sum(totalPaid, amount))
	}

	currencies, err := fe.getCurrencies(r.Context())
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve currencies"), http.StatusInternalServerError)
		return
	}

	reportOrder(w, order.GetOrder(), &totalPaid)
	if err := templates.ExecuteTemplate(w, "order", injectCommonTemplateData(r, map[string]interface{}{
		"show_currency":   false,
		"currencies":      currencies,
		"order":           order.GetOrder(),
		"total_paid":      &totalPaid,
		"recommendations": recommendations,
	})); err != nil {
		log.Println(err)
	}
}

func (fe *frontendServer) assistantHandler(w http.ResponseWriter, r *http.Request) {
	currencies, err := fe.getCurrencies(r.Context())
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "could not retrieve currencies"), http.StatusInternalServerError)
		return
	}

	if err := templates.ExecuteTemplate(w, "assistant", injectCommonTemplateData(r, map[string]interface{}{
		"show_currency": false,
		"currencies":    currencies,
	})); err != nil {
		log.Println(err)
	}
}

func (fe *frontendServer) logoutHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	log.Debug("logging out")
	for _, c := range r.Cookies() {
		c.Expires = time.Now().Add(-time.Hour * 24 * 365)
		c.MaxAge = -1
		http.SetCookie(w, c)
	}
	w.Header().Set("Location", baseUrl+"/")
	w.WriteHeader(http.StatusFound)
}

func (fe *frontendServer) getFundByID(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["ids"]
	if id == "" {
		return
	}

	p, err := fe.getFund(r.Context(), id)
	if err != nil {
		return
	}

	jsonData, err := json.Marshal(p)
	if err != nil {
		fmt.Println(err)
		return
	}

	w.Write(jsonData)
	w.WriteHeader(http.StatusOK)
}

func (fe *frontendServer) chatBotHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	type Response struct {
		Message string `json:"message"`
	}

	type LLMResponse struct {
		Content string         `json:"content"`
		Details map[string]any `json:"details"`
	}

	var response LLMResponse

	url := "http://" + fe.advisorAssistantSvcAddr
	req, err := http.NewRequest(http.MethodPost, url, r.Body)
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to create request"), http.StatusInternalServerError)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to send request"), http.StatusInternalServerError)
		return
	}

	body, err := io.ReadAll(res.Body)
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to read response"), http.StatusInternalServerError)
		return
	}

	fmt.Printf("%+v\n", body)
	fmt.Printf("%+v\n", res)

	err = json.Unmarshal(body, &response)
	if err != nil {
		renderHTTPError(log, r, w, errors.Wrap(err, "failed to unmarshal body"), http.StatusInternalServerError)
		return
	}

	// respond with the same message
	json.NewEncoder(w).Encode(Response{Message: response.Content})

	w.WriteHeader(http.StatusOK)
}

func (fe *frontendServer) setCurrencyHandler(w http.ResponseWriter, r *http.Request) {
	log := r.Context().Value(ctxKeyLog{}).(logrus.FieldLogger)
	cur := r.FormValue("currency_code")
	payload := validator.SetCurrencyPayload{Currency: cur}
	if err := payload.Validate(); err != nil {
		renderHTTPError(log, r, w, validator.ValidationErrorResponse(err), http.StatusUnprocessableEntity)
		return
	}
	log.WithField("curr.new", payload.Currency).WithField("curr.old", currentCurrency(r)).
		Debug("setting currency")

	if payload.Currency != "" {
		http.SetCookie(w, &http.Cookie{
			Name:   cookieCurrency,
			Value:  payload.Currency,
			MaxAge: cookieMaxAge,
		})
	}
	referer := r.Header.Get("referer")
	if referer == "" {
		referer = baseUrl + "/"
	}
	w.Header().Set("Location", referer)
	w.WriteHeader(http.StatusFound)
}

// chooseInsight queries for market insights and randomly chooses one, if
// available. It ignores the error retrieving it since it is not critical.
func (fe *frontendServer) chooseInsight(ctx context.Context, ctxKeys []string, log logrus.FieldLogger) *pb.Insight {
	insights, err := fe.getInsights(ctx, ctxKeys)
	if err != nil || len(insights) == 0 {
		log.WithField("error", err).Warn("failed to retrieve insights")
		return nil
	}
	return insights[rand.Intn(len(insights))]
}

func renderHTTPError(log logrus.FieldLogger, r *http.Request, w http.ResponseWriter, err error, code int) {
	// The details, with the stack trace, are for the log only.
	log.WithField("error", err).WithField("stack", fmt.Sprintf("%+v", err)).Error("request error")

	// The client can correct a 422, so that page says what was wrong.
	reason := ""
	if code == http.StatusUnprocessableEntity {
		reason = status.Convert(errors.Cause(err)).Message()
	}

	w.WriteHeader(code)

	if templateErr := templates.ExecuteTemplate(w, "error", injectCommonTemplateData(r, map[string]interface{}{
		"reason":      reason,
		"status_code": code,
		"status":      http.StatusText(code),
	})); templateErr != nil {
		log.Println(templateErr)
	}
}

func injectCommonTemplateData(r *http.Request, payload map[string]interface{}) map[string]interface{} {
	data := map[string]interface{}{
		"session_id":        sessionID(r),
		"request_id":        r.Context().Value(ctxKeyRequestID{}),
		"user_currency":     currentCurrency(r),
		"platform_css":      plat.css,
		"platform_name":     plat.provider,
		"brand_name":        brandName,
		"assistant_enabled": assistantEnabled,
		"deploymentDetails": deploymentDetailsMap,
		"frontendMessage":   frontendMessage,
		"currentYear":       time.Now().Year(),
		"baseUrl":           baseUrl,
	}

	for k, v := range payload {
		data[k] = v
	}

	return data
}

func currentCurrency(r *http.Request) string {
	c, _ := r.Cookie(cookieCurrency)
	if c != nil {
		return c.Value
	}
	return defaultCurrency
}

func sessionID(r *http.Request) string {
	v := r.Context().Value(ctxKeySessionID{})
	if v != nil {
		return v.(string)
	}
	return ""
}

func proposalIDs(c []*pb.ProposalItem) []string {
	out := make([]string, len(c))
	for i, v := range c {
		out[i] = v.GetFundId()
	}
	return out
}

// proposalSize is the number of different funds in the proposal.
func proposalSize(c []*pb.ProposalItem) int {
	return len(c)
}

// renderMoney writes an amount with its currency symbol and thousands separators.
func renderMoney(money pb.Money) string {
	units := strconv.FormatInt(money.GetUnits(), 10)
	for i := len(units) - 3; i > 0; i -= 3 {
		units = units[:i] + "," + units[i:]
	}
	return fmt.Sprintf("%s%s.%02d", renderCurrencyLogo(money.GetCurrencyCode()), units, money.GetNanos()/10000000)
}

func renderCurrencyLogo(currencyCode string) string {
	logos := map[string]string{
		"USD": "$",
		"CAD": "$",
		"JPY": "¥",
		"EUR": "€",
		"TRY": "₺",
		"GBP": "£",
	}

	logo := "$" //default
	if val, ok := logos[currencyCode]; ok {
		logo = val
	}
	return logo
}

func stringinSlice(slice []string, val string) bool {
	for _, item := range slice {
		if item == val {
			return true
		}
	}
	return false
}
