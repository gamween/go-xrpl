package lending_test

import (
	"encoding/hex"
	"math"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	mpttest "github.com/LeJamon/go-xrpl/internal/testing/mpt"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/protocol"
	"github.com/stretchr/testify/require"
)

const (
	vaultVersionLegacy = uint8(0)
	rangeLoanInterval  = uint32(943_000_000)
)

type rangeFixture struct {
	env             *jtx.TestEnv
	owner, borrower *jtx.Account
	vaultID         string
	vaultKey        keylet.Keylet
	brokerID        string
	brokerKey       keylet.Keylet
}

func newVersionedLendingEnv(t *testing.T, version uint8) *jtx.TestEnv {
	t.Helper()
	env := newLendingEnv(t)
	if version >= vault.VaultVersionCashBasis {
		env.EnableFeature("LendingProtocolV1_1")
	}
	if version >= vault.VaultVersionFixedPrecision {
		env.EnableFeature("LendingProtocolV1_3")
		env.EnableFeature("fixCleanup3_4_0")
	}
	env.Close()
	return env
}

func newXRPRangeBroker(t *testing.T, version uint8, deposit int64, configure ...func(*lending.LoanBrokerSet)) *rangeFixture {
	t.Helper()
	env := newVersionedLendingEnv(t, version)
	owner, borrower := jtx.NewAccount("range-owner"), jtx.NewAccount("range-borrower")
	env.FundAmount(owner, 60_000_000_000_000_000)
	env.FundAmount(borrower, 10_000_000_000_000)
	env.Close()
	return newRangeBroker(t, env, owner, borrower, tx.Asset{Currency: "XRP"}, tx.NewXRPAmount(deposit), configure...)
}

func newRangeBroker(t *testing.T, env *jtx.TestEnv, owner, borrower *jtx.Account, asset tx.Asset, deposit tx.Amount, configure ...func(*lending.LoanBrokerSet)) *rangeFixture {
	t.Helper()
	closedEnded := env.Rules().Enabled(amendment.FeatureLendingProtocolV1_1)
	sequence := env.Seq(owner)
	create := vault.NewVaultCreate(owner.Address, asset)
	create.Common.Fee = reserveIncrement
	kind, subscription := vault.VaultKindClosedEnded, env.NowRipple()+60
	redemption := subscription + rangeLoanInterval + 3_000_000
	if closedEnded {
		create.VaultKind, create.SubscriptionDate, create.RedemptionDate = &kind, &subscription, &redemption
	}
	jtx.RequireTxSuccess(t, env.Submit(create))
	f := &rangeFixture{
		env: env, owner: owner, borrower: borrower,
		vaultID: vaultID(owner, sequence), vaultKey: keylet.Vault(owner.AccountID(), sequence),
	}
	jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(owner.Address, f.vaultID, deposit)))
	if closedEnded {
		env.CloseToParentCloseTime(subscription + 1)
	}

	sequence = env.Seq(owner)
	broker := lending.NewLoanBrokerSet(owner.Address, f.vaultID)
	for _, apply := range configure {
		apply(broker)
	}
	jtx.RequireTxSuccess(t, env.Submit(broker))
	env.Close()
	f.brokerID, f.brokerKey = brokerID(owner, sequence), keylet.LoanBroker(owner.AccountID(), sequence)
	return f
}

func (f *rangeFixture) submitLoan(t *testing.T, principal string, configure func(*lending.LoanSet)) jtx.TxResult {
	t.Helper()
	total := uint32(1)
	set := lending.NewLoanSet(f.borrower.Address, f.brokerID, principal)
	set.PaymentTotal = &total
	configure(set)
	set.GetCommon().Fee = "20"
	result := submitCounterSignedLoanSet(t, f.env, f.borrower, f.owner, set)
	f.env.Close()
	return result
}

func (f *rangeFixture) payLate(sequence uint32, drops int64) jtx.TxResult {
	loanKey := keylet.Loan(f.brokerKey.Key, sequence)
	pay := lending.NewLoanPay(f.borrower.Address, strings.ToUpper(hex.EncodeToString(loanKey.Key[:])), tx.NewXRPAmount(drops))
	flags := lending.TfLoanLatePayment
	pay.GetCommon().Flags = &flags
	return f.env.Submit(pay)
}

func (f *rangeFixture) setLendingFix(t *testing.T, fix bool, version uint8) {
	t.Helper()
	setVaultLoanRules(f.env, map[string]bool{fixLendingV12: fix})
	got, _ := decodeLendingEntry(t, f.env, f.vaultKey)["LEVersion"].(int)
	require.EqualValues(t, version, got)
}

func forEachLendingFix(t *testing.T, name string, withoutFix ter.Result, run func(t *testing.T, fix bool, want ter.Result)) {
	t.Helper()
	t.Run(name+"/"+lendingFixName(false), func(t *testing.T) { run(t, false, withoutFix) })
	t.Run(name+"/"+lendingFixName(true), func(t *testing.T) { run(t, true, ter.TecLIMIT_EXCEEDED) })
}

func requireRefused(t *testing.T, result jtx.TxResult, want ter.Result) {
	t.Helper()
	require.Equal(t, want.String(), result.Code)
	require.Equal(t, want.IsTec(), result.Applied)
}

func withLongFullRateInterest(set *lending.LoanSet) {
	rate, interval := uint32(100_000), rangeLoanInterval
	set.InterestRate, set.PaymentInterval = &rate, &interval
}

func TestLoanSetAboveXRPRangeOnLegacyVault(t *testing.T) {
	for _, tc := range []struct {
		name      string
		principal string
		fullCover bool
	}{
		{name: "assets total", principal: "1600000000000000"},
		{name: "debt total", principal: "1700000000000000"},
		{name: "minimum cover", principal: "1700000000000000", fullCover: true},
	} {
		forEachLendingFix(t, tc.name, ter.TefEXCEPTION, func(t *testing.T, fix bool, want ter.Result) {
			f := newXRPRangeBroker(t, vaultVersionLegacy, 6_000_000_000_000_000, func(set *lending.LoanBrokerSet) {
				if rate := uint32(100_000); tc.fullCover {
					set.CoverRateMinimum, set.CoverRateLiquidation = &rate, &rate
				}
			})
			if tc.fullCover {
				jtx.RequireTxSuccess(t, f.env.Submit(lending.NewLoanBrokerCoverDeposit(
					f.owner.Address, f.brokerID, tx.NewXRPAmount(50_000_000_000_000_000))))
			}
			f.setLendingFix(t, fix, vaultVersionLegacy)
			jtx.RequireTxSuccess(t, f.submitLoan(t, "1600000000000000", withLongFullRateInterest))
			vaultBefore, brokerBefore := decodeLendingEntry(t, f.env, f.vaultKey), decodeLendingEntry(t, f.env, f.brokerKey)

			requireRefused(t, f.submitLoan(t, tc.principal, withLongFullRateInterest), want)
			require.Equal(t, vaultBefore, decodeLendingEntry(t, f.env, f.vaultKey))
			require.Equal(t, brokerBefore, decodeLendingEntry(t, f.env, f.brokerKey))
		})
	}
}

func TestVaultDepositTakesAssetsTotalAboveXRPRangeOnLegacyVault(t *testing.T) {
	forEachLendingFix(t, "legacy", ter.TefEXCEPTION, func(t *testing.T, fix bool, want ter.Result) {
		f := newXRPRangeBroker(t, vaultVersionLegacy, 6_000_000_000_000_000)
		f.setLendingFix(t, fix, vaultVersionLegacy)
		jtx.RequireTxSuccess(t, f.submitLoan(t, "1600000000000000", withLongFullRateInterest))
		before := decodeLendingEntry(t, f.env, f.vaultKey)

		deposit := vault.NewVaultDeposit(f.owner.Address, f.vaultID, tx.NewXRPAmount(47_000_000_000_000_000))
		requireRefused(t, f.env.Submit(deposit), want)
		require.Equal(t, before, decodeLendingEntry(t, f.env, f.vaultKey))
	})
}

func TestLoanSetTotalValueAboveXRPRange(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version uint8
	}{
		{"legacy", vaultVersionLegacy},
		{"cash basis", vault.VaultVersionCashBasis},
		{"fixed precision", vault.VaultVersionFixedPrecision},
	} {
		forEachLendingFix(t, tc.name, ter.TefEXCEPTION, func(t *testing.T, fix bool, want ter.Result) {
			f := newXRPRangeBroker(t, tc.version, 3_300_000_000_000_000)
			f.setLendingFix(t, fix, tc.version)
			before := decodeLendingEntry(t, f.env, f.vaultKey)
			requireRefused(t, f.submitLoan(t, "3300000000000000", withLongFullRateInterest), want)
			require.Equal(t, before, decodeLendingEntry(t, f.env, f.vaultKey))
		})
	}
}

func TestLoanPayLateInterestAboveXRPRange(t *testing.T) {
	const twentyFiveYears = 25 * oneYear
	for _, tc := range []struct {
		fix  bool
		want ter.Result
	}{{false, ter.TefEXCEPTION}, {true, ter.TecINSUFFICIENT_PAYMENT}} {
		t.Run(lendingFixName(tc.fix), func(t *testing.T) {
			f := newXRPRangeBroker(t, vault.VaultVersionFixedPrecision, 5_000_000_000_000_000)
			f.setLendingFix(t, tc.fix, vault.VaultVersionFixedPrecision)
			jtx.RequireTxSuccess(t, f.submitLoan(t, "5000000000000000", func(set *lending.LoanSet) {
				rate, interval := uint32(100_000), uint32(600)
				set.LateInterestRate, set.PaymentInterval = &rate, &interval
			}))
			loanKey := keylet.Loan(f.brokerKey.Key, 1)
			dueDate, ok := decodeLendingEntry(t, f.env, loanKey)["NextPaymentDueDate"].(uint32)
			require.True(t, ok)
			f.env.CloseToParentCloseTime(dueDate + twentyFiveYears)
			before := decodeLendingEntry(t, f.env, loanKey)

			requireRefused(t, f.payLate(1, 5_000_000_000_000_000), tc.want)
			require.Equal(t, before, decodeLendingEntry(t, f.env, loanKey))
		})
	}
}

func TestLoanPayTakesAssetsTotalAboveXRPRange(t *testing.T) {
	for _, tc := range []struct {
		name       string
		version    uint8
		withoutFix ter.Result
	}{
		{"legacy", vaultVersionLegacy, ter.TefEXCEPTION},
		{"cash basis", vault.VaultVersionCashBasis, ter.TefEXCEPTION},
		{"fixed precision", vault.VaultVersionFixedPrecision, ter.TecLIMIT_EXCEEDED},
	} {
		forEachLendingFix(t, tc.name, tc.withoutFix, func(t *testing.T, fix bool, want ter.Result) {
			const twentyAndAHalfYears = 646_488_000
			env := newVersionedLendingEnv(t, tc.version)
			owner, borrower := jtx.NewAccount("range-owner"), jtx.NewAccount("range-borrower")
			env.FundAmount(owner, 9_100_000_000_000_000)
			env.FundAmount(borrower, 90_800_000_000_000_000)
			env.Close()
			f := newRangeBroker(t, env, owner, borrower, tx.Asset{Currency: "XRP"}, tx.NewXRPAmount(9_000_000_000_000_000))
			f.setLendingFix(t, fix, tc.version)
			withLateInterest := func(set *lending.LoanSet) {
				rate, interval := uint32(100_000), uint32(600)
				set.LateInterestRate, set.PaymentInterval = &rate, &interval
			}
			for _, principal := range []string{"100000000000000", "4400000000000000", "4500000000000000"} {
				jtx.RequireTxSuccess(t, f.submitLoan(t, principal, withLateInterest))
			}
			dueDate, ok := decodeLendingEntry(t, env, keylet.Loan(f.brokerKey.Key, 1))["NextPaymentDueDate"].(uint32)
			require.True(t, ok)
			env.CloseToParentCloseTime(dueDate + twentyAndAHalfYears)
			jtx.RequireTxSuccess(t, f.payLate(1, 3_000_000_000_000_000))
			vaultBefore, loanBefore := decodeLendingEntry(t, env, f.vaultKey), decodeLendingEntry(t, env, keylet.Loan(f.brokerKey.Key, 2))

			requireRefused(t, f.payLate(2, 95_000_000_000_000_000), want)
			require.Equal(t, vaultBefore, decodeLendingEntry(t, env, f.vaultKey))
			require.Equal(t, loanBefore, decodeLendingEntry(t, env, keylet.Loan(f.brokerKey.Key, 2)))
		})
	}
}

func TestLoanBrokerCoverDepositAboveAssetRange(t *testing.T) {
	for _, tc := range []struct {
		name    string
		maximum int64
	}{
		{"XRP", 100_000_000_000_000_000},
		{"MPT", math.MaxInt64},
	} {
		forEachLendingFix(t, tc.name, ter.TefEXCEPTION, func(t *testing.T, fix bool, want ter.Result) {
			env := newVersionedLendingEnv(t, vault.VaultVersionFixedPrecision)
			owner, issuer := jtx.NewAccount("range-owner"), jtx.NewAccount("range-issuer")
			env.FundAmount(owner, 10_000_000_000)
			env.FundAmount(issuer, 10_000_000_000)
			asset, amount := tx.Asset{Currency: "XRP"}, tx.NewXRPAmount
			if tc.name == "MPT" {
				token := mpttest.NewMPTTester(t, env, issuer, mpttest.MPTInit{Holders: []*jtx.Account{owner}})
				token.Create(mpttest.CreateOpts{Flags: mpttest.TfMPTCanTransfer})
				token.Authorize(mpttest.AuthorizeOpts{Account: owner})
				token.Pay(issuer, owner, 20_000)
				asset, amount = tx.Asset{MPTIssuanceID: token.IssuanceID()}, token.MPTAmount
			}
			f := newRangeBroker(t, env, owner, issuer, asset, amount(1_000))
			f.setLendingFix(t, fix, vault.VaultVersionFixedPrecision)
			jtx.RequireTxSuccess(t, env.Submit(lending.NewLoanBrokerCoverDeposit(owner.Address, f.brokerID, amount(2))))
			before := decodeLendingEntry(t, env, f.brokerKey)

			result := env.Submit(lending.NewLoanBrokerCoverDeposit(owner.Address, f.brokerID, amount(tc.maximum-2)))
			jtx.RequireTxClaimed(t, result, ter.TecLIMIT_EXCEEDED.String())
			require.Equal(t, before, decodeLendingEntry(t, env, f.brokerKey))

			requireRefused(t, env.Submit(lending.NewLoanBrokerCoverDeposit(owner.Address, f.brokerID, amount(tc.maximum))), want)
			require.Equal(t, before, decodeLendingEntry(t, env, f.brokerKey))
		})
	}
}

func TestLoanSetInterestStopsAtOpenLimit(t *testing.T) {
	f := newXRPRangeBroker(t, vault.VaultVersionFixedPrecision, 8_999_999_999_999_000)
	interestEqualToPrincipal := func(set *lending.LoanSet) {
		rate, interval := uint32(100_000), protocol.SecondsInYear
		set.InterestRate, set.PaymentInterval = &rate, &interval
	}
	jtx.RequireTxSuccess(t, f.submitLoan(t, "1000", interestEqualToPrincipal))
	before := decodeLendingEntry(t, f.env, f.vaultKey)
	assertLendingField(t, "Vault", before, "YieldUnrealized", "1000")

	result := f.submitLoan(t, "1", interestEqualToPrincipal)
	jtx.RequireTxClaimed(t, result, ter.TecLIMIT_EXCEEDED.String())
	require.Equal(t, before, decodeLendingEntry(t, f.env, f.vaultKey))
}
