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
	"fmt"
	"math/rand"
	"time"
)

// CreateSettlementReference generates a reference such as "CI-QK-4821-0937264".
func CreateSettlementReference() string {
	return fmt.Sprintf("CI-%c%c-%s-%s",
		getRandomLetterCode(),
		getRandomLetterCode(),
		getRandomNumber(4),
		getRandomNumber(7),
	)
}

// SettlementDate is the next business day after the trade (T+1). Market holidays are not modelled.
func SettlementDate(trade time.Time) time.Time {
	// A trade at the weekend is dealt on Monday.
	for isWeekend(trade) {
		trade = trade.AddDate(0, 0, 1)
	}
	settle := trade.AddDate(0, 0, 1)
	for isWeekend(settle) {
		settle = settle.AddDate(0, 0, 1)
	}
	return settle
}

func isWeekend(t time.Time) bool {
	return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
}

// getRandomLetterCode generates a code point value for a capital letter.
func getRandomLetterCode() uint32 {
	return 65 + uint32(rand.Intn(26))
}

// getRandomNumber generates a string representation of a number with the requested number of digits.
func getRandomNumber(digits int) string {
	str := ""
	for i := 0; i < digits; i++ {
		str = fmt.Sprintf("%s%d", str, rand.Intn(10))
	}

	return str
}
