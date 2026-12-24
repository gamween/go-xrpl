package lending_test

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/accountset"
	"github.com/LeJamon/go-xrpl/internal/testing/trustset"
	"github.com/LeJamon/go-xrpl/internal/tx/account"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

const feeOnlyInstalment = 11

type instalmentEffect struct {
	value, managementFee, available, deployed, yield, debt, owner, cover string
	paid                                                                 uint32
}

func feeOnlyTerms(set *lending.LoanSet) {
	zeroInterestTerms("2", 12, oneYear, 0)(set)
	rate := uint32(45_500)
	set.InterestRate = &rate
}

func newFeeOnlyVault(t *testing.T, kind string, version uint8, withoutFix bool) *vaultLoanFixture {
	t.Helper()
	s := vaultLoanScenario{
		version: version, kind: kind, deposits: []int64{1_000_000}, withoutFix: withoutFix,
		managementFeeRate: 10_000, investment: 14 * oneYear, trust: 10_000_000_000_000_000,
	}
	if kind == "IOU" {
		s.scale = new(uint8)
	}
	f := newVaultBrokerFixture(t, s)
	f.fund(f.borrower, 1_000)
	return f
}

func (f *vaultLoanFixture) freezeOwner() {
	f.t.Helper()
	freeze := trustset.TrustSet(f.issuer, state.NewIssuedAmountFromValue(0, 0, f.asset.Currency, f.owner.Address)).
		Freeze().DeepFreeze().Build()
	jtx.RequireTxSuccess(f.t, f.env.Submit(freeze))
}

func (f *vaultLoanFixture) payInstalment(amount int64, flags uint32, want ter.Result) instalmentEffect {
	f.t.Helper()
	read := func() (numbers [8]state.XRPLNumber, remaining uint32) {
		loan := decodeLendingEntry(f.t, f.env, f.loanKey)
		vaultFields := decodeLendingEntry(f.t, f.env, f.vaultKey)
		broker := decodeLendingEntry(f.t, f.env, f.brokerKey)
		remaining, _ = loan["PaymentRemaining"].(uint32)
		return [8]state.XRPLNumber{
			matrixNumber(f.t, loan, "TotalValueOutstanding"),
			matrixNumber(f.t, loan, "ManagementFeeOutstanding"),
			matrixNumber(f.t, vaultFields, "AssetsAvailable"),
			matrixNumber(f.t, vaultFields, "AssetsDeployed"),
			matrixNumber(f.t, vaultFields, "YieldUnrealized"),
			matrixNumber(f.t, broker, "DebtTotal"),
			f.balance(f.owner),
			matrixNumber(f.t, broker, "CoverAvailable"),
		}, remaining
	}
	before, remainingBefore := read()
	require.Equal(f.t, want.String(), f.submitLoanPay(f.amount(amount, 0), flags).Code)
	after, remaining := read()
	change := func(i int) string { return after[i].Sub(before[i]).String() }
	return instalmentEffect{
		value: change(0), managementFee: change(1), available: change(2), deployed: change(3),
		yield: change(4), debt: change(5), owner: change(6), cover: change(7), paid: remainingBefore - remaining,
	}
}

func (f *vaultLoanFixture) payUpToFeeOnlyInstalment() {
	f.t.Helper()
	for range feeOnlyInstalment - 1 {
		effect := f.payInstalment(1, 0, ter.TesSUCCESS)
		require.Equal(f.t, "1", effect.available)
		require.Equal(f.t, "-1", effect.value)
		require.Equal(f.t, "0", effect.managementFee)
		require.Equal(f.t, uint32(1), effect.paid)
	}
}

func TestFeeOnlyInstalment(t *testing.T) {
	unpaidVault := instalmentEffect{
		value: "-1", managementFee: "-1", available: "0", deployed: "0", yield: "0", debt: "0", owner: "0", cover: "0", paid: 1,
	}
	toOwner, toCover, toSelf := unpaidVault, unpaidVault, unpaidVault
	toOwner.owner, toCover.cover = "1", "1"
	for _, tc := range []struct {
		name, kind   string
		late         bool
		ownerBorrows bool
		ownerFrozen  bool
		want         instalmentEffect
	}{
		{name: "on time", kind: "IOU", want: toOwner},
		{name: "on time", kind: "MPT", want: toOwner},
		{name: "late", kind: "IOU", late: true, want: toOwner},
		{name: "late", kind: "MPT", late: true, want: toOwner},
		{name: "into the cover", kind: "IOU", ownerFrozen: true, want: toCover},
		{name: "borrowed by the broker owner", kind: "IOU", ownerBorrows: true, want: toSelf},
		{name: "borrowed by the broker owner", kind: "MPT", ownerBorrows: true, want: toSelf},
	} {
		t.Run(tc.name+"/"+tc.kind, func(t *testing.T) {
			f := newFeeOnlyVault(t, tc.kind, vault.VaultVersionFixedPrecision, false)
			if tc.ownerBorrows {
				f.borrower = f.owner
				f.fund(f.owner, 100)
			}
			f.openLoan(f.borrower, 0, feeOnlyTerms)
			if tc.ownerBorrows {
				for range feeOnlyInstalment - 1 {
					f.payLoan(f.amount(1, 0), 0)
				}
			} else {
				f.payUpToFeeOnlyInstalment()
			}
			if tc.ownerFrozen {
				f.freezeOwner()
			}
			flags := uint32(0)
			if tc.late {
				f.closePastDue(1)
				flags = lending.TfLoanLatePayment
			}

			require.Equal(t, tc.want, f.payInstalment(1, flags, ter.TesSUCCESS))
			f.closePastDue(1)
			last := f.payInstalment(1, lending.TfLoanLatePayment, ter.TesSUCCESS)
			require.Equal(t, "1", last.available)
			require.Equal(t, "-1", last.deployed)
			require.Zero(t, f.loanLoss().remaining)
		})
	}
}

func TestFeeOnlyInstalmentIsRejectedWithoutFix(t *testing.T) {
	nothing := instalmentEffect{
		value: "0", managementFee: "0", available: "0", deployed: "0", yield: "0", debt: "0", owner: "0", cover: "0",
	}
	for name, version := range vaultVersions {
		for _, kind := range []string{"IOU", "MPT"} {
			if kind == "IOU" && version != vault.VaultVersionFixedPrecision {
				continue
			}
			t.Run(name+"/"+kind, func(t *testing.T) {
				f := newFeeOnlyVault(t, kind, version, true)
				f.openLoan(f.borrower, 0, feeOnlyTerms)
				for range 8 {
					require.Equal(t, "1", f.payInstalment(1, 0, ter.TesSUCCESS).available)
				}
				require.Equal(t, nothing, f.payInstalment(1, 0, ter.TecPRECISION_LOSS))
				f.closePastDue(1)
				require.Equal(t, nothing, f.payInstalment(1, lending.TfLoanLatePayment, ter.TecPRECISION_LOSS))
			})
		}
	}
}

func TestFeeOnlyInstalmentOnOlderVaults(t *testing.T) {
	for _, name := range []string{"legacy", "cash basis"} {
		t.Run(name, func(t *testing.T) {
			f := newFeeOnlyVault(t, "MPT", vaultVersions[name], false)
			f.openLoan(f.borrower, 0, feeOnlyTerms)
			f.payUpToFeeOnlyInstalment()
			require.Equal(t, instalmentEffect{
				value: "-1", managementFee: "-1", available: "0", deployed: "0", yield: "0", debt: "0", owner: "1", cover: "0", paid: 1,
			}, f.payInstalment(1, 0, ter.TesSUCCESS))
			require.Equal(t, "1", f.payInstalment(1, 0, ter.TesSUCCESS).available)
			require.Zero(t, f.loanLoss().remaining)
		})
	}
}

func TestFeeOnlyInstalmentBelowTheUnitOfTheCoverIsForgiven(t *testing.T) {
	const openLimit, serviceFee = int64(9_000_000_000_000_000), "1000000000000000"
	f := newFeeOnlyVault(t, "IOU", vault.VaultVersionFixedPrecision, false)
	f.fund(f.owner, openLimit)
	f.fund(f.borrower, 2_000_000_000_000_000)
	jtx.RequireTxSuccess(t, f.env.Submit(lending.NewLoanBrokerCoverDeposit(f.owner.Address, f.brokerID, f.amount(openLimit, 0))))
	f.openLoan(f.borrower, 0, feeOnlyTerms)
	feeOnlyLoan := f.loanKey
	f.openLoan(f.borrower, 0, func(set *lending.LoanSet) {
		zeroInterestTerms("1000", 12, oneYear, 0)(set)
		fee := serviceFee
		set.LoanServiceFee = &fee
	})
	f.freezeOwner()
	f.payLoan(f.amount(1_000_000_000_001_000, 0), 0)
	require.Equal(t, "1e16", f.coverAvailable())

	f.loanKey = feeOnlyLoan
	f.payUpToFeeOnlyInstalment()
	borrower := f.balance(f.borrower)
	require.Equal(t, instalmentEffect{
		value: "-1", managementFee: "-1", available: "0", deployed: "0", yield: "0", debt: "0", owner: "0", cover: "0", paid: 1,
	}, f.payInstalment(1, 0, ter.TesSUCCESS))
	require.Equal(t, borrower, f.balance(f.borrower))
}

func TestFeeOnlyLateInstalmentOfAnImpairedLoan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		missed uint32
		want   loanLoss
	}{
		{"still late", 2, loanLoss{true, 1, "1"}},
		{"up to date", 1, loanLoss{false, 1, "0"}},
	} {
		for _, kind := range assetKinds {
			for _, borrower := range []string{"borrower", "broker owner"} {
				t.Run(tc.name+"/"+kind+"/"+borrower, func(t *testing.T) {
					f := newFeeOnlyVault(t, kind, vault.VaultVersionFixedPrecision, false)
					if borrower == "broker owner" {
						f.borrower = f.owner
						f.fund(f.owner, 100)
					}
					f.openLoan(f.borrower, 0, feeOnlyTerms)
					for range feeOnlyInstalment - 1 {
						f.payLoan(f.amount(1, 0), 0)
					}
					f.impairAfterMissedDueDates(tc.missed)

					f.payLoan(f.amount(1, 0), lending.TfLoanLatePayment)
					require.Equal(t, tc.want, f.loanLoss())
					require.Equal(t, "1", f.deployed())
				})
			}
		}
	}
}

func TestTerminalPaymentByTheBrokerOwnerBelowTheVaultUnitMovesNothing(t *testing.T) {
	for _, fix := range []bool{true, false} {
		t.Run(lendingFixName(fix), func(t *testing.T) {
			f := newCoarsenedVault(t, !fix, func(f *vaultLoanFixture) {
				f.openLoan(f.owner, 0, func(set *lending.LoanSet) {
					zeroInterestTerms("0.5", 5, 1_000*oneDay, 0)(set)
					fee := "0.1"
					set.LoanServiceFee = &fee
				})
			})
			f.borrower = f.owner
			clearRipple := accountset.AccountSet(f.issuer).ClearFlag(account.AccountSetFlagDefaultRipple).Build()
			jtx.RequireTxSuccess(t, f.env.Submit(clearRipple))
			f.env.DisableFeature("fixCleanup3_4_0")
			f.env.Close()
			before, owners := f.loanBalances(), f.env.OwnerCount(f.owner)

			jtx.RequireTxSuccess(t, f.submitLoanPay(f.amount(1, 0), 0))
			require.Equal(t, loanBalanceChange{"0", "-0.5", "0", "0", "0"}, f.loanBalances().changeSince(before))
			require.Equal(t, owners, f.env.OwnerCount(f.owner))
			require.Zero(t, f.loanLoss().remaining)
		})
	}
}
