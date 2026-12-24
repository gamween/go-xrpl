package lending_test

import (
	"cmp"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/accountset"
	mpttest "github.com/LeJamon/go-xrpl/internal/testing/mpt"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

const vaultLoanGrace = uint32(60)

type vaultLoanScenario struct {
	version              uint8
	kind                 string
	deposits             []int64
	principal            int64
	coverRateMinimum     uint32
	coverRateLiquidation uint32
	cover                int64
	vaultFlags           uint32
	withoutFix           bool
	ownerHolds           bool
	issuerOwns           bool
	managementFeeRate    uint16
	investment           uint32
	scale                *uint8
	trust                int64
	terms                func(*lending.LoanSet)
}

type vaultLoanFixture struct {
	t                       *testing.T
	env                     *jtx.TestEnv
	issuer, owner, borrower *jtx.Account
	holders                 []*jtx.Account
	asset                   tx.Asset
	fund                    func(*jtx.Account, int64)
	vaultID, brokerID       string
	vaultKey, brokerKey     keylet.Keylet
	loanKey                 keylet.Keylet
	subscription            uint32
	redemption              uint32
}

func newVaultLoanFixture(t *testing.T, s vaultLoanScenario) *vaultLoanFixture {
	t.Helper()
	f := newVaultBrokerFixture(t, s)
	principal := s.principal
	if principal == 0 {
		for _, deposit := range s.deposits {
			principal += deposit
		}
	}
	f.openLoan(f.borrower, principal, s.terms)
	return f
}

func newVaultBrokerFixture(t *testing.T, s vaultLoanScenario) *vaultLoanFixture {
	t.Helper()
	env := jtx.NewTestEnv(t)
	fixed := s.version == vault.VaultVersionFixedPrecision
	setVaultLoanRules(env, map[string]bool{
		"SingleAssetVault":       true,
		"LendingProtocol":        true,
		"LendingProtocolV1_1":    s.version != 0,
		"LendingProtocolV1_3":    fixed && s.withoutFix,
		"fixCleanup3_4_0":        true,
		"fixCleanup3_5_0":        true,
		"fixLendingProtocolV1_2": fixed && !s.withoutFix,
	})

	f := &vaultLoanFixture{
		t: t, env: env,
		issuer: jtx.NewAccount("issuer"), owner: jtx.NewAccount("owner"), borrower: jtx.NewAccount("borrower"),
	}
	accounts := []*jtx.Account{f.owner, f.borrower}
	if s.issuerOwns {
		f.owner, accounts = f.issuer, accounts[1:]
	}
	for i := range s.deposits {
		if s.ownerHolds && i == 0 {
			f.holders = append(f.holders, f.owner)
			continue
		}
		holder := jtx.NewAccount("holder" + strconv.Itoa(i))
		f.holders = append(f.holders, holder)
		accounts = append(accounts, holder)
	}
	env.FundAmount(f.issuer, 10_000_000_000)
	for _, account := range accounts {
		env.FundAmount(account, 10_000_000_000)
	}
	f.createAsset(s, accounts)
	f.fund(f.owner, s.cover)

	f.openVault(s)
	return f
}

func (f *vaultLoanFixture) openVault(s vaultLoanScenario) {
	f.t.Helper()
	f.createVault(s)
	setVaultLoanRules(f.env, map[string]bool{"fixLendingProtocolV1_2": !s.withoutFix})
	for i, holder := range f.holders {
		f.fund(holder, s.deposits[i])
		jtx.RequireTxSuccess(f.t, f.env.Submit(vault.NewVaultDeposit(holder.Address, f.vaultID, f.amount(s.deposits[i], 0))))
	}
	if f.subscription != 0 {
		f.env.CloseToParentCloseTime(f.subscription + 1)
	}
	f.createBroker(s)
}

func setVaultLoanRules(env *jtx.TestEnv, amendments map[string]bool) {
	for name, enabled := range amendments {
		if enabled {
			env.EnableFeature(name)
		} else {
			env.DisableFeature(name)
		}
	}
	env.Close()
}

func (f *vaultLoanFixture) createAsset(s vaultLoanScenario, accounts []*jtx.Account) {
	f.t.Helper()
	switch s.kind {
	case "XRP":
		f.asset = tx.Asset{Currency: "XRP"}
		f.fund = func(*jtx.Account, int64) {}
	case "IOU":
		f.asset = tx.Asset{Currency: "USD", Issuer: f.issuer.Address}
		jtx.RequireTxSuccess(f.t, f.env.Submit(accountset.AccountSet(f.issuer).AllowClawback().Build()))
		for _, account := range accounts {
			f.env.Trust(account, f.amount(cmp.Or(s.trust, 1_000_000), 0))
		}
		f.fund = func(account *jtx.Account, value int64) {
			if value != 0 {
				f.env.PayIOU(f.issuer, account, f.issuer, "USD", float64(value))
			}
		}
	case "MPT":
		token := mpttest.NewMPTTesterNoFund(f.t, f.env, f.issuer)
		token.Create(mpttest.CreateOpts{Flags: mpttest.TfMPTCanTransfer | mpttest.TfMPTCanClawback | mpttest.TfMPTCanLock})
		f.asset = tx.Asset{MPTIssuanceID: token.IssuanceID()}
		for _, account := range accounts {
			token.Authorize(mpttest.AuthorizeOpts{Account: account})
		}
		f.fund = func(account *jtx.Account, value int64) {
			if value != 0 {
				token.Pay(f.issuer, account, value)
			}
		}
	default:
		f.t.Fatalf("unsupported asset kind %q", s.kind)
	}
}

func (f *vaultLoanFixture) amount(mantissa int64, exponent int) tx.Amount {
	switch {
	case f.asset.IsMPT():
		return state.NewMPTAmountWithIssuanceID(mantissa, f.issuer.Address, f.asset.MPTIssuanceID)
	case f.asset.IsNative():
		return tx.NewXRPAmount(mantissa)
	default:
		return state.NewIssuedAmountFromValue(mantissa, exponent, f.asset.Currency, f.asset.Issuer)
	}
}

func (f *vaultLoanFixture) createVault(s vaultLoanScenario) {
	f.t.Helper()
	sequence := f.env.Seq(f.owner)
	create := vault.NewVaultCreate(f.owner.Address, f.asset)
	create.Common.Fee = reserveIncrement
	create.Common.Flags = &s.vaultFlags
	create.Scale = s.scale
	if s.version != 0 {
		kind := vault.VaultKindClosedEnded
		f.subscription = f.env.NowRipple() + 60
		f.redemption = f.subscription + cmp.Or(s.investment, 1_000_000)
		create.VaultKind, create.SubscriptionDate, create.RedemptionDate = &kind, &f.subscription, &f.redemption
	}
	jtx.RequireTxSuccess(f.t, f.env.Submit(create))
	f.vaultID, f.vaultKey = vaultID(f.owner, sequence), keylet.Vault(f.owner.AccountID(), sequence)
	require.Equal(f.t, s.version, f.vault().LEVersion)
}

func (f *vaultLoanFixture) createBroker(s vaultLoanScenario) {
	f.t.Helper()
	sequence := f.env.Seq(f.owner)
	broker := lending.NewLoanBrokerSet(f.owner.Address, f.vaultID)
	broker.CoverRateMinimum, broker.CoverRateLiquidation = &s.coverRateMinimum, &s.coverRateLiquidation
	broker.ManagementFeeRate = &s.managementFeeRate
	jtx.RequireTxSuccess(f.t, f.env.Submit(broker))
	f.brokerID, f.brokerKey = brokerID(f.owner, sequence), keylet.LoanBroker(f.owner.AccountID(), sequence)
	if s.cover != 0 {
		jtx.RequireTxSuccess(f.t, f.env.Submit(lending.NewLoanBrokerCoverDeposit(f.owner.Address, f.brokerID, f.amount(s.cover, 0))))
	}
}

func (f *vaultLoanFixture) openLoan(borrower *jtx.Account, principal int64, terms func(*lending.LoanSet)) jtx.TxResult {
	f.t.Helper()
	result := f.submitLoan(borrower, principal, terms)
	jtx.RequireTxSuccess(f.t, result)
	return result
}

func (f *vaultLoanFixture) submitLoan(borrower *jtx.Account, principal int64, terms func(*lending.LoanSet)) jtx.TxResult {
	f.t.Helper()
	sequence, ok := decodeLendingEntry(f.t, f.env, f.brokerKey)["LoanSequence"].(uint32)
	require.True(f.t, ok)
	interval, payments, grace := uint32(120), uint32(1), vaultLoanGrace
	loan := lending.NewLoanSet(borrower.Address, f.brokerID, strconv.FormatInt(principal, 10))
	loan.GetCommon().Fee = "20"
	loan.PaymentInterval, loan.PaymentTotal, loan.GracePeriod = &interval, &payments, &grace
	if terms != nil {
		terms(loan)
	}
	f.loanKey = keylet.Loan(f.brokerKey.Key, sequence)
	return submitCounterSignedLoanSet(f.t, f.env, borrower, f.owner, loan)
}

func (f *vaultLoanFixture) defaultLoan() {
	f.t.Helper()
	f.closePastDue(vaultLoanGrace + 1)
	f.manageLoan(lending.TfLoanDefault)
}

func (f *vaultLoanFixture) impairLoan() {
	f.t.Helper()
	f.closePastDue(1)
	f.manageLoan(lending.TfLoanImpair)
}

func (f *vaultLoanFixture) defaultImpairedLoan() {
	f.t.Helper()
	f.env.CloseToParentCloseTime(f.env.NowRipple() + vaultLoanGrace + 1)
	f.manageLoan(lending.TfLoanDefault)
}

func (f *vaultLoanFixture) closePastDue(late uint32) {
	f.t.Helper()
	due, ok := decodeLendingEntry(f.t, f.env, f.loanKey)["NextPaymentDueDate"].(uint32)
	require.True(f.t, ok)
	f.env.CloseToParentCloseTime(due + late)
}

func (f *vaultLoanFixture) manageLoan(flags uint32) {
	f.t.Helper()
	manage := lending.NewLoanManage(f.owner.Address, f.loanID())
	manage.Common.Flags = &flags
	jtx.RequireTxSuccess(f.t, f.env.Submit(manage))
}

func (f *vaultLoanFixture) loanID() string {
	return strings.ToUpper(hex.EncodeToString(f.loanKey.Key[:]))
}

func (f *vaultLoanFixture) vault() *vault.VaultLending {
	f.t.Helper()
	info, err := vault.ReadVaultLending(f.env.Ledger(), f.vaultKey)
	require.NoError(f.t, err)
	require.NotNil(f.t, info)
	return info
}

func (f *vaultLoanFixture) assetsTotal() string {
	return f.vault().AssetsTotalNumber(f.env.Rules()).String()
}

func (f *vaultLoanFixture) payLoan(amount tx.Amount, flags uint32) {
	f.t.Helper()
	pay := lending.NewLoanPay(f.borrower.Address, f.loanID(), amount)
	pay.Common.Flags = &flags
	jtx.RequireTxSuccess(f.t, f.env.Submit(pay))
}

func (f *vaultLoanFixture) deleteLoan() {
	f.t.Helper()
	jtx.RequireTxSuccess(f.t, f.env.Submit(lending.NewLoanDelete(f.owner.Address, f.loanID())))
}

func (f *vaultLoanFixture) deleteEmptyVault() {
	f.t.Helper()
	jtx.RequireTxSuccess(f.t, f.env.Submit(lending.NewLoanBrokerDelete(f.owner.Address, f.brokerID)))
	jtx.RequireTxSuccess(f.t, f.env.Submit(vault.NewVaultDelete(f.owner.Address, f.vaultID)))
	require.False(f.t, f.env.LedgerEntryExists(f.vaultKey))
}

func (f *vaultLoanFixture) reachRedemption() {
	f.t.Helper()
	if f.redemption != 0 {
		f.env.CloseToParentCloseTime(f.redemption + 1)
	}
}

func (f *vaultLoanFixture) shareAmount(shares uint64) tx.Amount {
	f.t.Helper()
	id := f.vault().ShareMPTID
	return state.NewMPTAmountWithIssuanceID(int64(shares), "", hex.EncodeToString(id[:]))
}

func (f *vaultLoanFixture) shares(holder *jtx.Account) uint64 {
	f.t.Helper()
	return f.tokens(f.vault().ShareMPTID, holder)
}

func (f *vaultLoanFixture) balance(account *jtx.Account) state.XRPLNumber {
	f.t.Helper()
	var amount tx.Amount
	switch {
	case f.asset.IsMPT():
		raw, err := hex.DecodeString(f.asset.MPTIssuanceID)
		require.NoError(f.t, err)
		amount = f.amount(int64(f.tokens([24]byte(raw), account)), 0)
	case f.asset.IsNative():
		amount = f.amount(int64(f.env.Balance(account)), 0)
	default:
		amount = *f.env.IOUBalance(account, f.issuer, f.asset.Currency)
	}
	return tx.NumberContextForRules(f.env.Rules()).FromAmount(amount, state.RoundToNearest)
}

func (f *vaultLoanFixture) submitPaying(holder *jtx.Account, transaction tx.Transaction) (code, paid string) {
	f.t.Helper()
	before := f.balance(holder)
	result := f.env.Submit(transaction)
	change := f.balance(holder).Sub(before)
	if f.asset.IsNative() {
		change = change.Add(state.NewXRPLNumber(int64(f.env.BaseFee()), 0))
	}
	return result.Code, change.String()
}

func (f *vaultLoanFixture) tokens(issuanceID [24]byte, holder *jtx.Account) uint64 {
	f.t.Helper()
	key := keylet.MPTokenByID(issuanceID, holder.AccountID())
	if !f.env.LedgerEntryExists(key) {
		return 0
	}
	raw, err := f.env.LedgerEntry(key)
	require.NoError(f.t, err)
	token, err := state.ParseMPToken(raw)
	require.NoError(f.t, err)
	return token.MPTAmount
}
