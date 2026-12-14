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
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/frontend/genproto"
)

const defaultBrandName = "Cymbal Investments"

// brandNameFromEnv is the firm's name on every page. Set BRAND_NAME to change it.
func brandNameFromEnv() string {
	if name := strings.TrimSpace(os.Getenv("BRAND_NAME")); name != "" {
		return name
	}
	return defaultBrandName
}

// holding is one fund in a proposal and the amount proposed for it, in the client's currency.
type holding struct {
	fund   *pb.Fund
	amount float64
}

type classShare struct {
	Name    string
	Percent int
}

// profile sums up a proposal: what it is invested in, how risky it is and what it costs to hold.
type profile struct {
	Mix             []classShare
	RiskLevel       int32   // 1 to 7, weighted by amount
	ExpenseRatioBps float64 // weighted by amount
}

// profileOf weights each fund by its amount. An empty proposal has an empty profile.
func profileOf(holdings []holding) profile {
	total := 0.0
	for _, h := range holdings {
		total += h.amount
	}
	if total <= 0 {
		return profile{}
	}

	var names []string
	weights := map[string]float64{}
	risk, bps := 0.0, 0.0
	for _, h := range holdings {
		w := h.amount / total
		class := h.fund.GetAssetClass()
		if _, ok := weights[class]; !ok {
			names = append(names, class)
		}
		weights[class] += w
		risk += w * float64(h.fund.GetRiskLevel())
		bps += w * float64(h.fund.GetExpenseRatioBps())
	}

	out := profile{RiskLevel: int32(math.Round(risk)), ExpenseRatioBps: bps}
	for i, p := range wholePercents(names, weights) {
		out.Mix = append(out.Mix, classShare{Name: names[i], Percent: p})
	}
	return out
}

// wholePercents rounds weights to whole percents that still add up to 100 (largest remainder method).
func wholePercents(names []string, weights map[string]float64) []int {
	out := make([]int, len(names))
	left := 100
	for i, n := range names {
		out[i] = int(math.Floor(weights[n] * 100))
		left -= out[i]
	}
	for ; left > 0; left-- {
		best := 0
		for i, n := range names {
			if weights[n]*100-float64(out[i]) > weights[names[best]]*100-float64(out[best]) {
				best = i
			}
		}
		out[best]++
	}
	return out
}

func toFloat(m *pb.Money) float64 {
	return float64(m.GetUnits()) + float64(m.GetNanos())/1e9
}

// renderPercent writes basis points as a percentage: 62 is "0.62%".
func renderPercent(bps interface{}) string {
	switch v := bps.(type) {
	case int32:
		return fmt.Sprintf("%.2f%%", float64(v)/100)
	case float64:
		return fmt.Sprintf("%.2f%%", v/100)
	}
	return ""
}

// renderDate turns 2026-12-15 into "Tuesday, December 15, 2026".
func renderDate(date string) string {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return date
	}
	return t.Format("Monday, January 2, 2006")
}

func riskLabel(level int32) string {
	switch {
	case level <= 2:
		return "Lower risk"
	case level <= 4:
		return "Medium risk"
	case level == 5:
		return "Medium to high risk"
	default:
		return "Higher risk"
	}
}
