package lmath

import (
	"math"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/tx/ter"
)

func TestFitsAtLoanScale(t *testing.T) {
	xrp := Asset{Integral: true, Native: true}
	for _, tc := range []struct {
		name          string
		asset         Asset
		largest, over N
		scale         int
	}{
		{"XRP", xrp, num(1, 17), num(100_000_000_000_000_001, 0), 0},
		{"MPT", mpt, num(math.MaxInt64, 0), num(math.MaxInt64, 0).Add(num(10, 0)), 0},
		{"IOU", iou, num(9_999_999_999_999_999, 0), num(1, 16), 0},
		{"IOU at scale -2", iou, num(9_999_999_999_999_999, -2), num(1, 14), -2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !fitsAtLoanScale(tc.asset, tc.largest, tc.scale) {
				t.Errorf("fitsAtLoanScale(%s) = false, want true", tc.largest)
			}
			if fitsAtLoanScale(tc.asset, tc.over, tc.scale) {
				t.Errorf("fitsAtLoanScale(%s) = true, want false", tc.over)
			}
		})
	}
}

func TestInstalmentsStopAtTheSizeLimit(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		rules                  Rules
		terms                  loanTerms
		serviceFee, amount     N
		paymentType            LoanPaymentType
		payments               uint32
		principal, serviceFees N
	}{
		{
			"three of four fit", withV12, loanTerms{asset: iou, principal: num(5, 13), payments: 10, scale: -2},
			num(23, 12), num(112, 12), PaymentOverpayment, 3, num(15, 12), num(69, 12),
		},
		{
			"without fixLendingProtocolV1_2", withoutV12, loanTerms{asset: iou, principal: num(5, 13), payments: 10, scale: -2},
			num(23, 12), num(112, 12), PaymentOverpayment, 4, num(20, 12), num(92, 12),
		},
		{
			"overpayment past the limit", withV12, loanTerms{asset: iou, principal: num(5, 13), payments: 10, scale: -2},
			num(23, 12), num(110, 12), PaymentOverpayment, 3, num(15, 12), num(69, 12),
		},
		{
			"overpayment below the limit", withV12, loanTerms{asset: iou, principal: num(5, 13), payments: 10, scale: -2},
			num(23, 12), num(85, 12), PaymentOverpayment, 3, num(16, 12), num(69, 12),
		},
		{
			"one unit past the MPT maximum", withV12, loanTerms{asset: mpt, principal: num(2, 0), payments: 2},
			num(math.MaxInt64/2, 0), num(math.MaxInt64, 0), PaymentRegular, 1, num(1, 0), num(math.MaxInt64/2, 0),
		},
		{
			"first instalment is past the limit", withV12, loanTerms{asset: iou, principal: num(2, 13), payments: 10, scale: -2},
			num(1, 14), num(306, 12), PaymentRegular, 1, num(2, 12), num(1, 14),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terms := tc.terms
			terms.interval = month
			loan := terms.open(t, tc.rules)
			loan.LoanServiceFee = tc.serviceFee
			parts, result := LoanMakePayment(tc.rules, terms.asset, loan.StartDate, loan, 0, tc.amount, tc.paymentType)
			if result != ter.TesSUCCESS {
				t.Fatalf("got %s, want tesSUCCESS", result)
			}
			if paid := terms.payments - loan.PaymentRemaining; paid != tc.payments {
				t.Errorf("instalments paid: got %d, want %d", paid, tc.payments)
			}
			eq(t, "principal", parts.PrincipalPaid, tc.principal)
			eq(t, "fee", parts.FeePaid, tc.serviceFees)
		})
	}
}
