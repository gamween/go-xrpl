package lending_test

import (
	"fmt"
	"math"
	"strconv"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/lending/lmath"
	"github.com/LeJamon/go-xrpl/internal/tx/payment"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

type loanFees struct {
	principal                 string
	service, late, close      string
	interest, closeInterest   uint32
	payments, interval, flags uint32
}

func (l loanFees) apply(set *lending.LoanSet) {
	for _, field := range []struct {
		value string
		to    **string
	}{{l.service, &set.LoanServiceFee}, {l.late, &set.LatePaymentFee}, {l.close, &set.ClosePaymentFee}} {
		if field.value != "" {
			*field.to = &field.value
		}
	}
	set.PrincipalRequested = l.principal
	set.InterestRate, set.CloseInterestRate, set.PaymentTotal = &l.interest, &l.closeInterest, &l.payments
	if l.interval != 0 {
		set.PaymentInterval = &l.interval
	}
	set.SetFlags(l.flags)
}

func newIOULimitVault(t *testing.T, version uint8, fix bool, deposit, borrowerFunds int64) *vaultLoanFixture {
	t.Helper()
	scale := uint8(2)
	f := newVaultBrokerFixture(t, vaultLoanScenario{
		version: version, kind: "IOU", deposits: []int64{deposit}, withoutFix: !fix,
		investment: 100_000_000, scale: &scale, trust: 1_000_000_000_000_000_000,
	})
	f.fund(f.owner, 1_000)
	f.fund(f.borrower, borrowerFunds)
	return f
}

func forEachVaultVersionAndLendingFix(t *testing.T, run func(t *testing.T, version uint8, fix bool)) {
	t.Helper()
	for name, version := range vaultVersions {
		for _, fix := range []bool{true, false} {
			t.Run(name+"/"+lendingFixName(fix), func(t *testing.T) { run(t, version, fix) })
		}
	}
}

func TestLoanSetBoundsFixedFees(t *testing.T) {
	const largest = math.MaxInt64
	mptAmount := func(value int64) string { return strconv.FormatInt(value, 10) }
	mptCases := []struct {
		name string
		loan loanFees
		fits bool
	}{
		{"service fee at the limit", loanFees{payments: 4, service: mptAmount(largest - 251)}, true},
		{"service fee past the limit", loanFees{payments: 4, service: mptAmount(largest - 250)}, false},
		{"late fee past the limit", loanFees{payments: 4, late: mptAmount(largest - 250)}, false},
		{"close fee at the limit", loanFees{payments: 4, close: mptAmount(largest - 1_000)}, true},
		{"close fee past the limit", loanFees{payments: 4, close: mptAmount(largest - 999)}, false},
		{"one instalment, service fee at the limit", loanFees{payments: 1, service: mptAmount(largest - 1_000)}, true},
		{"two instalments, service fee past the limit by the extra unit", loanFees{payments: 2, service: mptAmount(largest - 500)}, false},
		{"one instalment, close fee at the maximum", loanFees{payments: 1, close: mptAmount(largest)}, true},
	}
	iouCases := []struct {
		name string
		loan loanFees
		fits bool
	}{
		{"service fee at the limit", loanFees{payments: 4, service: "97499999999999.98"}, true},
		{"service fee past the limit by the extra unit", loanFees{payments: 4, service: "97499999999999.99"}, false},
		{"late fee at the limit", loanFees{payments: 4, late: "97499999999999.98"}, true},
		{"late fee past the limit", loanFees{payments: 4, late: "97499999999999.99"}, false},
		{"service and late fees past the limit together", loanFees{payments: 4, service: "50000000000000", late: "47500000000000"}, false},
		{"close fee at the limit", loanFees{payments: 4, close: "89999999999999.99"}, true},
		{"close fee past the limit", loanFees{payments: 4, close: "90000000000000"}, false},
		{"close fee and interest at the limit", loanFees{payments: 4, close: "87999999999999.99", closeInterest: 20_000}, true},
		{"close fee and interest past the limit", loanFees{payments: 4, close: "88000000000000", closeInterest: 20_000}, false},
		{"one instalment, service fee at the limit", loanFees{payments: 1, service: "89999999999999.99"}, true},
		{"two instalments, service fee past the limit by the extra unit", loanFees{payments: 2, service: "94999999999999.99"}, false},
		{"one instalment, close fee past the limit", loanFees{payments: 1, close: "95000000000000"}, true},
		{"two instalments, close fee past the limit", loanFees{payments: 2, close: "95000000000000"}, false},
		{"small fees on a loan under the limit", loanFees{payments: 1, principal: "89999999999999.99", service: "0.01", late: "0.01"}, true},
		{"no close fee on a loan under the limit", loanFees{payments: 1, principal: "89999999999999.99", closeInterest: 100_000}, true},
	}

	forEachVaultVersionAndLendingFix(t, func(t *testing.T, version uint8, fix bool) {
		requireResult := func(t *testing.T, f *vaultLoanFixture, loan loanFees, fits bool, scale any) {
			t.Helper()
			result := f.submitLoan(f.borrower, 0, loan.apply)
			if fix && !fits {
				jtx.RequireTxClaimed(t, result, ter.TecPRECISION_LOSS.String())
				require.False(t, f.env.LedgerEntryExists(f.loanKey))
				return
			}
			jtx.RequireTxSuccess(t, result)
			require.Equal(t, scale, decodeLendingEntry(t, f.env, f.loanKey)["LoanScale"])
		}
		for _, tc := range mptCases {
			t.Run("MPT/"+tc.name, func(t *testing.T) {
				f := newVaultBrokerFixture(t, vaultLoanScenario{version: version, kind: "MPT", deposits: []int64{2_000}, withoutFix: !fix})
				tc.loan.principal = "1000"
				requireResult(t, f, tc.loan, tc.fits, nil)
			})
		}
		for _, tc := range iouCases {
			t.Run("IOU/"+tc.name, func(t *testing.T) {
				if tc.loan.principal == "" {
					tc.loan.principal = "10000000000000"
				}
				requireResult(t, newIOULimitVault(t, version, fix, 90_000_000_000_000, 0), tc.loan, tc.fits, -2)
			})
		}
	})
}

func TestLoanPayStopsAtTheSizeLimit(t *testing.T) {
	type outcome struct {
		remaining          uint32
		debit, vault, fees string
	}
	three, overpaid := outcome{7, "84e12", "15e12", "69e12"}, outcome{7, "85e12", "16e12", "69e12"}
	for _, tc := range []struct {
		name             string
		amount           int64
		flags            uint32
		with, withoutFix outcome
	}{
		{"four instalments", 112, 0, three, outcome{6, "112e12", "2e13", "92e12"}},
		{"four instalments with the overpayment flag", 112, lending.TfLoanOverpayment, three, outcome{6, "112e12", "2e13", "92e12"}},
		{"overpayment past the limit", 110, lending.TfLoanOverpayment, three, outcome{7, "11e13", "41e12", "69e12"}},
		{"overpayment below the limit", 85, lending.TfLoanOverpayment, overpaid, overpaid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forEachVaultVersionAndLendingFix(t, func(t *testing.T, version uint8, fix bool) {
				want := tc.withoutFix
				if fix {
					want = tc.with
				}
				f := newIOULimitVault(t, version, fix, 60_000_000_000_000, 300_000_000_000_000)
				f.openLoan(f.borrower, 0, loanFees{principal: "50000000000000", service: "23000000000000", payments: 10, flags: lending.TfLoanOverpayment}.apply)
				available := func() state.XRPLNumber {
					return matrixNumber(t, decodeLendingEntry(t, f.env, f.vaultKey), "AssetsAvailable")
				}
				borrower, owner, vaultAssets := f.balance(f.borrower), f.balance(f.owner), available()

				f.payLoan(f.amount(tc.amount, 12), tc.flags)

				require.Equal(t, want.remaining, decodeLendingEntry(t, f.env, f.loanKey)["PaymentRemaining"])
				require.Equal(t, want.debit, borrower.Sub(f.balance(f.borrower)).String())
				require.Equal(t, want.vault, available().Sub(vaultAssets).String())
				require.Equal(t, want.fees, f.balance(f.owner).Sub(owner).String())
			})
		})
	}
}

func TestLoanPayStopsAtTheMPTMaximum(t *testing.T) {
	for name, version := range vaultVersions {
		t.Run(name, func(t *testing.T) {
			const fee = math.MaxInt64 / 2
			f := newVaultBrokerFixture(t, vaultLoanScenario{version: version, kind: "MPT", deposits: []int64{2}})
			f.openLoan(f.borrower, 0, loanFees{principal: "2", service: strconv.Itoa(fee), payments: 2}.apply)
			f.fund(f.borrower, math.MaxInt64-2)

			f.payLoan(f.amount(math.MaxInt64, 0), 0)

			require.EqualValues(t, 1, decodeLendingEntry(t, f.env, f.loanKey)["PaymentRemaining"])
			require.Equal(t, strconv.Itoa(math.MaxInt64-fee-1), f.balance(f.borrower).String())
		})
	}
}

func TestLoanWithFeesPastTheSizeLimitStaysRepayable(t *testing.T) {
	for name, version := range vaultVersions {
		t.Run(name, func(t *testing.T) {
			f := newIOULimitVault(t, version, false, 90_000_000_000_000, 3_000_000_000_000_000)
			open := func(loan loanFees) keylet.Keylet {
				loan.principal, loan.payments = "20000000000000", 10
				f.openLoan(f.borrower, 0, loan.apply)
				require.EqualValues(t, -2, decodeLendingEntry(t, f.env, f.loanKey)["LoanScale"])
				return f.loanKey
			}
			regular, full, late := open(loanFees{service: "1e14"}), open(loanFees{close: "1e14"}), open(loanFees{late: "1e14"})
			overpaid := open(loanFees{service: "1e14", flags: lending.TfLoanOverpayment})
			setLendingV12(f.env, true)
			pay := func(loan keylet.Keylet, amount int64, flags uint32, want string, remaining uint32) {
				t.Helper()
				f.loanKey = loan
				before := f.balance(f.borrower)
				f.payLoan(f.amount(amount, 12), flags)
				require.Equal(t, want, before.Sub(f.balance(f.borrower)).String())
				loanRemaining, _ := decodeLendingEntry(t, f.env, loan)["PaymentRemaining"].(uint32)
				require.Equal(t, remaining, loanRemaining)
			}

			pay(regular, 306, 0, "102e12", 9)
			for remaining := range uint32(9) {
				pay(regular, 102, 0, "102e12", 8-remaining)
			}
			periodicPayment := decodeLendingEntry(t, f.env, overpaid)["PeriodicPayment"]
			pay(overpaid, 103, lending.TfLoanOverpayment, "102e12", 9)
			require.Equal(t, periodicPayment, decodeLendingEntry(t, f.env, overpaid)["PeriodicPayment"])
			pay(full, 200, lending.TfLoanFullPayment, "12e13", 0)
			f.loanKey = late
			f.closePastDue(20)
			pay(late, 200, lending.TfLoanLatePayment, "102e12", 9)
		})
	}
}

func TestLoanFeeAboveTheNumberDigits(t *testing.T) {
	const instalmentLoan = "5198461379.86"
	for _, tc := range []struct {
		name              string
		deposit           int64
		scale             uint8
		managementFeeRate uint16
		loan              loanFees
		flags             uint32
		fee               int
		offer             int64
		credited          string
	}{
		{"service fee", 1_000_000_000_000, 2, 0, loanFees{principal: instalmentLoan, service: "1e30", interest: 1_000}, 0, 30, 1, "173282097.098"},
		{"late fee", 1_000_000_000_000, 2, 0, loanFees{principal: instalmentLoan, late: "1e30", interest: 1_000}, lending.TfLoanLatePayment, 30, 1, "173282097.098"},
		{"close fee", 3_000_000_000, 6, 10_000, loanFees{principal: "1000", close: "1e25", interest: 10_000, closeInterest: 100_000}, lending.TfLoanFullPayment, 25, 2, "1900"},
	} {
		for _, fix := range []bool{true, false} {
			t.Run(tc.name+"/"+lendingFixName(fix), func(t *testing.T) {
				version := vaultVersions["cash basis"]
				if fix {
					version = vaultVersions["fixed precision"]
				}
				f := newVaultBrokerFixture(t, vaultLoanScenario{
					version: version, kind: "IOU", deposits: []int64{tc.deposit}, withoutFix: !fix,
					scale: &tc.scale, trust: 1_000_000_000_000_000_000, managementFeeRate: tc.managementFeeRate,
				})
				for _, account := range []*jtx.Account{f.owner, f.borrower} {
					f.env.Trust(account, f.amount(1, 31))
				}
				jtx.RequireTxSuccess(t, f.env.Submit(payment.NewPayment(f.issuer.Address, f.borrower.Address, f.amount(2, tc.fee))))
				tc.loan.payments, tc.loan.interval = 30, 60
				if fix {
					jtx.RequireTxClaimed(t, f.submitLoan(f.borrower, 0, tc.loan.apply), ter.TecPRECISION_LOSS.String())
					require.False(t, f.env.LedgerEntryExists(f.loanKey))
					return
				}
				f.openLoan(f.borrower, 0, tc.loan.apply)
				if tc.flags == lending.TfLoanLatePayment {
					f.closePastDue(20)
				}
				available := matrixNumber(t, decodeLendingEntry(t, f.env, f.vaultKey), "AssetsAvailable")
				borrower := f.balance(f.borrower)

				f.payLoan(f.amount(tc.offer, tc.fee), tc.flags)

				fee := fmt.Sprintf("1e%d", tc.fee)
				require.Equal(t, fee, borrower.Sub(f.balance(f.borrower)).String())
				require.Equal(t, fee, f.balance(f.owner).String())
				require.Equal(t, tc.credited, matrixNumber(t, decodeLendingEntry(t, f.env, f.vaultKey), "AssetsAvailable").Sub(available).String())
			})
		}
	}
}

func TestLoanPayLateInterestMayPassTheSizeLimit(t *testing.T) {
	const interval, overdue = uint32(49_500_000), uint32(49_400_000)
	for name, version := range vaultVersions {
		t.Run(name, func(t *testing.T) {
			f := newIOULimitVault(t, version, true, 90_000_000_000_000, 1_000_000_000_000_000)
			f.openLoan(f.borrower, 0, func(set *lending.LoanSet) {
				loanFees{principal: "50000000000000.01", late: "123.45", payments: 2}.apply(set)
				lateRate, paymentInterval := uint32(100_000), interval
				set.LateInterestRate, set.PaymentInterval = &lateRate, &paymentInterval
			})
			f.closePastDue(overdue)
			available := func() state.XRPLNumber {
				return matrixNumber(t, decodeLendingEntry(t, f.env, f.vaultKey), "AssetsAvailable")
			}
			borrower, owner, vaultAssets := f.balance(f.borrower), f.balance(f.owner), available()

			f.payLoan(f.amount(5, 14), lending.TfLoanLatePayment)

			debit := borrower.Sub(f.balance(f.borrower))
			created := available().Sub(vaultAssets).Add(f.balance(f.owner).Sub(owner)).Sub(debit)
			require.Positive(t, debit.Cmp(lmath.Num(1, 14)))
			bound := lmath.Num(6, -1)
			require.True(t, created.Cmp(bound) <= 0 && created.Cmp(bound.Negate()) >= 0, "%s created", created)
			require.EqualValues(t, 1, decodeLendingEntry(t, f.env, f.loanKey)["PaymentRemaining"])
		})
	}
}
