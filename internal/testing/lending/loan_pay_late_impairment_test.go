package lending_test

import (
	"cmp"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

var assetKinds = []string{"XRP", "IOU", "MPT"}

const latePaymentInterval = uint32(120)

type impairedLoanScenario struct {
	vaultLoanScenario
	missedDueDates uint32
	interval       uint32
	payments       uint32
	interestRate   uint32
	loanFlags      uint32
	unpaidLoan     int64
}

type loanLoss struct {
	impaired  bool
	remaining uint32
	loss      string
}

func newImpairedInstalmentLoan(t *testing.T, s impairedLoanScenario) (f *vaultLoanFixture, unpaid keylet.Keylet) {
	t.Helper()
	s.deposits = []int64{10_000}
	s.interval, s.payments = cmp.Or(s.interval, latePaymentInterval), cmp.Or(s.payments, 5)
	terms := func(payments uint32) func(*lending.LoanSet) {
		return func(set *lending.LoanSet) {
			set.PaymentInterval, set.PaymentTotal, set.InterestRate = &s.interval, &payments, &s.interestRate
			set.SetFlags(s.loanFlags)
		}
	}
	f = newVaultBrokerFixture(t, s.vaultLoanScenario)
	f.fund(f.borrower, 1_000)
	if s.unpaidLoan != 0 {
		f.openLoan(f.borrower, s.unpaidLoan, terms(5))
		unpaid = f.loanKey
	}
	f.openLoan(f.borrower, 1_000, terms(s.payments))
	loan := f.loanKey
	f.impairAfterMissedDueDates(s.missedDueDates)
	if s.unpaidLoan != 0 {
		f.loanKey = unpaid
		f.manageLoan(lending.TfLoanImpair)
		f.loanKey = loan
	}
	return f, unpaid
}

func (f *vaultLoanFixture) impairAfterMissedDueDates(missed uint32) {
	f.t.Helper()
	interval, ok := decodeLendingEntry(f.t, f.env, f.loanKey)["PaymentInterval"].(uint32)
	require.True(f.t, ok)
	f.closePastDue((missed-1)*interval + interval/2)
	f.manageLoan(lending.TfLoanImpair)
}

func (f *vaultLoanFixture) loanLoss() loanLoss {
	f.t.Helper()
	loan := decodeLendingEntry(f.t, f.env, f.loanKey)
	remaining, _ := loan["PaymentRemaining"].(uint32)
	return loanLoss{
		impaired:  loan["Flags"].(uint32)&lending.LsfLoanImpaired != 0,
		remaining: remaining,
		loss:      matrixNumber(f.t, decodeLendingEntry(f.t, f.env, f.vaultKey), "LossUnrealized").String(),
	}
}

func (f *vaultLoanFixture) deployed() string {
	f.t.Helper()
	return matrixNumber(f.t, decodeLendingEntry(f.t, f.env, f.vaultKey), "AssetsDeployed").String()
}

func (f *vaultLoanFixture) deleteLoanAndVault() {
	f.t.Helper()
	f.deleteLoan()
	f.reachRedemption()
	holder := f.holders[0]
	jtx.RequireTxSuccess(f.t, f.env.Submit(vault.NewVaultWithdraw(holder.Address, f.vaultID, f.shareAmount(f.shares(holder)))))
	f.deleteEmptyVault()
}

func TestLatePaymentsKeepAStillLateLoanImpaired(t *testing.T) {
	for _, tc := range []struct {
		name     string
		scenario impairedLoanScenario
		amount   int64
		states   []loanLoss
	}{
		{"catch up after two still late payments", impairedLoanScenario{missedDueDates: 3}, 200,
			[]loanLoss{{true, 4, "800"}, {true, 3, "600"}, {false, 2, "0"}}},
		{"one missed instalment", impairedLoanScenario{missedDueDates: 1}, 200, []loanLoss{{false, 4, "0"}}},
		{"pay off one by one", impairedLoanScenario{missedDueDates: 5}, 200,
			[]loanLoss{{true, 4, "800"}, {true, 3, "600"}, {true, 2, "400"}, {true, 1, "200"}, {false, 0, "0"}}},
		{"single instalment", impairedLoanScenario{missedDueDates: 1, payments: 1}, 1_000, []loanLoss{{false, 0, "0"}}},
		{"another impaired loan, still late", impairedLoanScenario{missedDueDates: 3, unpaidLoan: 500}, 200, []loanLoss{{true, 4, "1300"}}},
		{"another impaired loan, up to date", impairedLoanScenario{missedDueDates: 1, unpaidLoan: 500}, 200, []loanLoss{{false, 4, "500"}}},
		{"without fixLendingProtocolV1_2", impairedLoanScenario{
			missedDueDates: 3, vaultLoanScenario: vaultLoanScenario{withoutFix: true},
		}, 200, []loanLoss{{false, 4, "0"}, {false, 3, "0"}}},
	} {
		for _, kind := range assetKinds {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				s := tc.scenario
				s.kind, s.version = kind, vault.VaultVersionFixedPrecision
				f, unpaid := newImpairedInstalmentLoan(t, s)
				for _, want := range tc.states {
					f.payLoan(f.amount(tc.amount, 0), lending.TfLoanLatePayment)
					f.env.Close()
					require.Equal(t, want, f.loanLoss())
				}
				require.Equal(t, "10000", f.assetsTotal())
				if f.loanLoss().remaining == 0 {
					f.deleteLoanAndVault()
				}
				if s.unpaidLoan != 0 {
					require.NotZero(t, decodeLendingEntry(t, f.env, unpaid)["Flags"].(uint32)&lending.LsfLoanImpaired)
				}
			})
		}
	}
}

func TestLatePaymentUnimpairsALateLoanOnACashBasisVault(t *testing.T) {
	for _, kind := range assetKinds {
		t.Run(kind, func(t *testing.T) {
			f, _ := newImpairedInstalmentLoan(t, impairedLoanScenario{
				vaultLoanScenario: vaultLoanScenario{version: vault.VaultVersionCashBasis, kind: kind}, missedDueDates: 3,
			})
			unimpair := lending.NewLoanManage(f.owner.Address, f.loanID())
			unimpair.SetFlags(lending.TfLoanUnimpair)
			jtx.RequireTxClaimed(t, f.env.Submit(unimpair), jtx.TecNO_PERMISSION)
			require.Equal(t, loanLoss{true, 5, "1000"}, f.loanLoss())

			f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)
			require.Equal(t, loanLoss{false, 4, "0"}, f.loanLoss())
		})
	}
}

func TestLatePaymentAroundTheNextDueDate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pastDue uint32
		want    loanLoss
	}{
		{"due now", 0, loanLoss{false, 4, "0"}},
		{"past due", 10, loanLoss{true, 4, "800"}},
	} {
		for _, kind := range assetKinds {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				f, _ := newImpairedInstalmentLoan(t, impairedLoanScenario{
					vaultLoanScenario: vaultLoanScenario{version: vault.VaultVersionFixedPrecision, kind: kind}, missedDueDates: 1,
				})
				f.closePastDue(latePaymentInterval + tc.pastDue)
				f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)
				require.Equal(t, tc.want, f.loanLoss())
			})
		}
	}
}

func TestStillLateLoanDefaults(t *testing.T) {
	for _, tc := range []struct {
		name           string
		cover          int64
		coverRate      uint32
		total, covered string
	}{
		{"without cover", 0, 0, "9200", "0"},
		{"with cover", 100, 10_000, "9240", "60"},
	} {
		for _, kind := range assetKinds {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				f, _ := newImpairedInstalmentLoan(t, impairedLoanScenario{
					vaultLoanScenario: vaultLoanScenario{
						version: vault.VaultVersionFixedPrecision, kind: kind,
						cover: tc.cover, coverRateMinimum: tc.coverRate, coverRateLiquidation: 5 * tc.coverRate,
					},
					missedDueDates: 3,
				})
				f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)
				f.manageLoan(lending.TfLoanDefault)
				require.Equal(t, "0", f.loanLoss().loss)
				require.Equal(t, "0", f.deployed())
				require.Equal(t, tc.total, f.assetsTotal())
				require.Equal(t, tc.covered, matrixNumber(t, decodeLendingEntry(t, f.env, f.brokerKey), "CoverAvailable").String())

				f.deleteLoanAndVault()
			})
		}
	}
}

func TestStillLateLoanRejects(t *testing.T) {
	manage := func(flags uint32) func(*vaultLoanFixture) tx.Transaction {
		return func(f *vaultLoanFixture) tx.Transaction {
			manage := lending.NewLoanManage(f.owner.Address, f.loanID())
			manage.SetFlags(flags)
			return manage
		}
	}
	pay := func(amount int64, flags uint32) func(*vaultLoanFixture) tx.Transaction {
		return func(f *vaultLoanFixture) tx.Transaction {
			pay := lending.NewLoanPay(f.borrower.Address, f.loanID(), f.amount(amount, 0))
			pay.SetFlags(flags)
			return pay
		}
	}
	remove := func(f *vaultLoanFixture) tx.Transaction { return lending.NewLoanDelete(f.owner.Address, f.loanID()) }
	for _, tc := range []struct {
		name     string
		submit   func(*vaultLoanFixture) tx.Transaction
		want     ter.Result
		pastDue  uint32
		loanFlag uint32
	}{
		{name: "impairment", submit: manage(lending.TfLoanImpair), want: ter.TecNO_PERMISSION},
		{name: "unimpairment", submit: manage(lending.TfLoanUnimpair), want: ter.TecNO_PERMISSION},
		{name: "default inside the grace period", submit: manage(lending.TfLoanDefault), want: ter.TecTOO_SOON, pastDue: 10},
		{name: "regular payment", submit: pay(900, 0), want: ter.TecEXPIRED, loanFlag: lending.TfLoanOverpayment},
		{name: "full payment", submit: pay(900, lending.TfLoanFullPayment), want: ter.TecEXPIRED, loanFlag: lending.TfLoanOverpayment},
		{name: "overpayment", submit: pay(900, lending.TfLoanOverpayment), want: ter.TecEXPIRED, loanFlag: lending.TfLoanOverpayment},
		{name: "late payment that is too small", submit: pay(199, lending.TfLoanLatePayment), want: ter.TecINSUFFICIENT_PAYMENT},
		{name: "deletion", submit: remove, want: ter.TecHAS_OBLIGATIONS},
	} {
		for _, kind := range assetKinds {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				s := impairedLoanScenario{
					vaultLoanScenario: vaultLoanScenario{version: vault.VaultVersionFixedPrecision, kind: kind},
					missedDueDates:    3, loanFlags: tc.loanFlag,
				}
				if tc.pastDue != 0 {
					s.missedDueDates = 1
				}
				f, _ := newImpairedInstalmentLoan(t, s)
				if tc.pastDue != 0 {
					f.closePastDue(latePaymentInterval + tc.pastDue)
				}
				f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)

				jtx.RequireTxClaimed(t, f.env.Submit(tc.submit(f)), tc.want.String())
				require.Equal(t, loanLoss{true, 4, "800"}, f.loanLoss())
				require.Equal(t, "800", f.deployed())
				require.Equal(t, "10000", f.assetsTotal())
			})
		}
	}
}

func TestLoanImpairedAndCaughtUpRepeatedly(t *testing.T) {
	for _, kind := range assetKinds {
		t.Run(kind, func(t *testing.T) {
			f, _ := newImpairedInstalmentLoan(t, impairedLoanScenario{
				vaultLoanScenario: vaultLoanScenario{version: vault.VaultVersionFixedPrecision, kind: kind}, missedDueDates: 2,
			})
			payLate := func(want loanLoss) {
				t.Helper()
				f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)
				require.Equal(t, want, f.loanLoss())
				f.env.Close()
			}
			payLate(loanLoss{true, 4, "800"})
			payLate(loanLoss{false, 3, "0"})
			f.payLoan(f.amount(200, 0), 0)
			f.impairAfterMissedDueDates(1)
			require.Equal(t, loanLoss{true, 2, "400"}, f.loanLoss())
			payLate(loanLoss{false, 1, "0"})
			f.impairAfterMissedDueDates(1)
			require.Equal(t, loanLoss{true, 1, "200"}, f.loanLoss())
			payLate(loanLoss{false, 0, "0"})
		})
	}
}

func TestVaultDebitKeepsTheLossOfAStillLateLoan(t *testing.T) {
	withdraw := func(f *vaultLoanFixture, holder string) tx.Transaction {
		return vault.NewVaultWithdraw(holder, f.vaultID, f.amount(1_000, 0))
	}
	clawback := func(f *vaultLoanFixture, holder string) tx.Transaction {
		claw := vault.NewVaultClawback(f.issuer.Address, f.vaultID, holder)
		amount := f.amount(500, 0)
		claw.Amount = &amount
		return claw
	}
	for _, tc := range []struct {
		name, kind string
		debit      func(*vaultLoanFixture, string) tx.Transaction
		total      string
	}{
		{"withdraw", "XRP", withdraw, "9000"},
		{"withdraw", "IOU", withdraw, "9000"},
		{"withdraw", "MPT", withdraw, "9000"},
		{"clawback", "IOU", clawback, "9500"},
		{"clawback", "MPT", clawback, "9500"},
	} {
		t.Run(tc.name+"/"+tc.kind, func(t *testing.T) {
			f, _ := newImpairedInstalmentLoan(t, impairedLoanScenario{
				vaultLoanScenario: vaultLoanScenario{version: vault.VaultVersionFixedPrecision, kind: tc.kind}, missedDueDates: 3,
			})
			f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)
			f.reachRedemption()

			jtx.RequireTxSuccess(t, f.env.Submit(tc.debit(f, f.holders[0].Address)))
			require.Equal(t, loanLoss{true, 4, "800"}, f.loanLoss())
			require.Equal(t, "800", f.deployed())

			for range 4 {
				f.payLoan(f.amount(200, 0), lending.TfLoanLatePayment)
				f.env.Close()
			}
			require.Equal(t, loanLoss{false, 0, "0"}, f.loanLoss())
			require.Equal(t, "0", f.deployed())
			require.Equal(t, tc.total, f.assetsTotal())
		})
	}
}

func TestLatePaymentKeepsThePrincipalOfAnInterestLoanAsLoss(t *testing.T) {
	principal := map[string]string{"XRP": "801", "IOU": "800.633192", "MPT": "801"}
	for _, tc := range []struct {
		name     string
		missed   uint32
		payments int
		feeRate  uint16
	}{
		{"still late", 3, 1, 0},
		{"still late with a management fee", 3, 1, 10_000},
		{"up to date", 1, 1, 0},
		{"paid off", 5, 5, 0},
	} {
		for _, kind := range assetKinds {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				f, _ := newImpairedInstalmentLoan(t, impairedLoanScenario{
					vaultLoanScenario: vaultLoanScenario{
						version: vault.VaultVersionFixedPrecision, kind: kind, managementFeeRate: tc.feeRate,
					},
					missedDueDates: tc.missed, interval: 100_000, interestRate: 50_000,
				})
				for range tc.payments {
					f.payLoan(f.amount(202, 0), lending.TfLoanLatePayment)
				}
				want := loanLoss{tc.missed == 3, uint32(5 - tc.payments), "0"}
				owed := principal[kind]
				if tc.payments == 5 {
					owed = "0"
				}
				if want.impaired {
					want.loss = owed
				}
				require.Equal(t, want, f.loanLoss())
				require.Equal(t, owed, f.deployed())
			})
		}
	}
}
