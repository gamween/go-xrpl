package lending_test

import (
	"encoding/hex"
	"strings"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	txsign "github.com/LeJamon/go-xrpl/internal/tx/sign"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

const (
	legacyRedemptionBuffer uint32 = 60
	redemptionBuffer       uint32 = 121
)

type closedEndedLoanFixture struct {
	env        *jtx.TestEnv
	owner      *jtx.Account
	borrower   *jtx.Account
	vaultID    string
	brokerID   string
	brokerKey  [32]byte
	submission uint32
	redemption uint32
}

func newClosedEndedLoanFixture(t *testing.T) closedEndedLoanFixture {
	t.Helper()
	return newClosedEndedLoanFixtureWith(t, 180)
}

func newClosedEndedLoanFixtureWith(t *testing.T, investmentPeriod uint32, amendments ...string) closedEndedLoanFixture {
	t.Helper()
	env := newLendingEnv(t)
	env.EnableFeature("LendingProtocolV1_1")
	for _, name := range amendments {
		env.EnableFeature(name)
	}
	env.Close()
	owner := jtx.NewAccount("closed-ended-owner")
	borrower := jtx.NewAccount("closed-ended-borrower")
	env.FundAmount(owner, 10_000_000_000)
	env.FundAmount(borrower, 10_000_000_000)

	vaultSequence := env.Seq(owner)
	subscription := env.NowRipple() + 60
	redemption := subscription + investmentPeriod
	kind := vault.VaultKindClosedEnded
	create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "XRP"})
	create.Common.Fee = reserveIncrement
	create.VaultKind = &kind
	create.SubscriptionDate = &subscription
	create.RedemptionDate = &redemption
	jtx.RequireTxSuccess(t, env.Submit(create))
	vaultID := vaultID(owner, vaultSequence)
	jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(owner.Address, vaultID, tx.NewXRPAmount(2_000_000_000))))

	brokerSequence := env.Seq(owner)
	jtx.RequireTxSuccess(t, env.Submit(lending.NewLoanBrokerSet(owner.Address, vaultID)))
	return closedEndedLoanFixture{
		env:        env,
		owner:      owner,
		borrower:   borrower,
		vaultID:    vaultID,
		brokerID:   brokerID(owner, brokerSequence),
		brokerKey:  keylet.LoanBroker(owner.AccountID(), brokerSequence).Key,
		submission: subscription,
		redemption: redemption,
	}
}

func closedEndedLoanSet(t *testing.T, f closedEndedLoanFixture, interval uint32, configure ...func(*lending.LoanSet)) *lending.LoanSet {
	t.Helper()
	loan := lending.NewLoanSet(f.borrower.Address, f.brokerID, "1000000")
	total := uint32(1)
	loan.PaymentInterval = &interval
	loan.PaymentTotal = &total
	loan.Counterparty = f.owner.Address
	for _, apply := range configure {
		apply(loan)
	}
	loan.GetCommon().Fee = "20"
	loan.GetCommon().SigningPubKey = strings.ToUpper(f.borrower.PublicKeyHex())
	signature, err := txsign.SignCounterpartyWithRules(
		loan,
		strings.ToUpper(f.owner.PublicKeyHex()),
		"00"+strings.ToUpper(f.owner.PrivateKeyHex()),
		f.env.Rules(),
	)
	if err != nil {
		t.Fatalf("sign counterparty: %v", err)
	}
	loan.GetCommon().CounterpartySignature = signature
	return loan
}

func TestLoanSetClosedEndedPhaseBoundariesIntegration(t *testing.T) {
	f := newClosedEndedLoanFixture(t)
	f.env.CloseToParentCloseTime(f.submission)
	sequence := f.env.Seq(f.borrower)
	result := f.env.Submit(closedEndedLoanSet(t, f, 60))
	jtx.RequireTxClaimed(t, result, "tecTOO_SOON")
	require.Equal(t, 2*f.env.BaseFee(), result.Fee)
	require.Equal(t, sequence+1, f.env.Seq(f.borrower))

	f.env.CloseToParentCloseTime(f.redemption)
	sequence = f.env.Seq(f.borrower)
	result = f.env.Submit(closedEndedLoanSet(t, f, 60))
	jtx.RequireTxClaimed(t, result, jtx.TecEXPIRED)
	require.Equal(t, 2*f.env.BaseFee(), result.Fee)
	require.Equal(t, sequence+1, f.env.Seq(f.borrower))
}

func TestLoanSetClosedEndedRedemptionBufferIntegration(t *testing.T) {
	f := newClosedEndedLoanFixture(t)
	f.env.CloseToParentCloseTime(f.submission + 1)
	start := f.env.NowRipple()
	interval := f.redemption - legacyRedemptionBuffer - start
	if interval < 60 {
		t.Fatalf("exact-buffer interval %d is below the protocol minimum", interval)
	}
	sequence := f.env.Seq(f.borrower)
	result := f.env.Submit(closedEndedLoanSet(t, f, interval))
	jtx.RequireTxSuccess(t, result)
	require.Equal(t, 2*f.env.BaseFee(), result.Fee)
	require.Equal(t, sequence+1, f.env.Seq(f.borrower))

	f = newClosedEndedLoanFixture(t)
	f.env.CloseToParentCloseTime(f.submission + 1)
	start = f.env.NowRipple()
	interval = f.redemption - legacyRedemptionBuffer - start + 1
	sequence = f.env.Seq(f.borrower)
	result = f.env.Submit(closedEndedLoanSet(t, f, interval))
	jtx.RequireTxClaimed(t, result, "tecNO_PERMISSION")
	require.Equal(t, 2*f.env.BaseFee(), result.Fee)
	require.Equal(t, sequence+1, f.env.Seq(f.borrower))
}

func scheduleAmendments(fix bool) []string {
	if fix {
		return []string{"fixCleanup3_4_0", "fixLendingProtocolV1_2"}
	}
	return []string{"fixCleanup3_4_0"}
}

func TestLoanSetClosedEndedMaturityBound(t *testing.T) {
	const (
		payments         uint32 = 2
		grace            uint32 = 3600
		defaultGrace     uint32 = 60
		investmentPeriod uint32 = 365 * 24 * 3600
	)
	for _, tc := range []struct {
		name  string
		fix   bool
		gap   uint32
		grace uint32
		want  string
	}{
		{name: "without fix at the bound", gap: legacyRedemptionBuffer, grace: grace, want: jtx.TesSUCCESS},
		{name: "without fix inside the bound", gap: legacyRedemptionBuffer - 1, grace: grace, want: jtx.TecNO_PERMISSION},
		{name: "with fix at the bound", fix: true, gap: grace + redemptionBuffer, grace: grace, want: jtx.TesSUCCESS},
		{name: "with fix inside the bound", fix: true, gap: grace + redemptionBuffer - 1, grace: grace, want: jtx.TecNO_PERMISSION},
		{name: "with fix at the legacy bound", fix: true, gap: legacyRedemptionBuffer, grace: grace, want: jtx.TecNO_PERMISSION},
		{name: "with fix and default grace at the bound", fix: true, gap: defaultGrace + redemptionBuffer, want: jtx.TesSUCCESS},
		{name: "with fix and default grace inside the bound", fix: true, gap: defaultGrace + redemptionBuffer - 1, want: jtx.TecNO_PERMISSION},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClosedEndedLoanFixtureWith(t, investmentPeriod+tc.gap, scheduleAmendments(tc.fix)...)
			f.env.CloseToParentCloseTime(f.submission + 2)
			schedule := f.redemption - tc.gap - f.env.NowRipple()
			require.Zero(t, schedule%payments)

			result := f.env.Submit(closedEndedLoanSet(t, f, schedule/payments, func(loan *lending.LoanSet) {
				total := payments
				loan.PaymentTotal = &total
				if tc.grace != 0 {
					loan.GracePeriod = &tc.grace
				}
			}))
			require.Equal(t, tc.want, result.Code)
		})
	}
}

func TestLoanSetFitsShortestInvestmentPeriod(t *testing.T) {
	for _, tc := range []struct {
		name     string
		interval uint32
		want     string
	}{
		{name: "shortest loan", interval: 60, want: jtx.TesSUCCESS},
		{name: "one second longer", interval: 61, want: jtx.TecNO_PERMISSION},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClosedEndedLoanFixtureWith(t, 481, scheduleAmendments(true)...)
			latestStart := f.submission + 240
			f.env.CloseToParentCloseTime(latestStart)
			require.Equal(t, latestStart, f.env.NowRipple())
			require.Equal(t, tc.want, f.env.Submit(closedEndedLoanSet(t, f, tc.interval)).Code)
		})
	}
}

func TestClosedEndedLoanIsManageableBeforeRedemption(t *testing.T) {
	const grace uint32 = 60
	for _, tc := range []struct {
		name     string
		fix      bool
		flag     uint32
		jump     uint32
		withdraw string
	}{
		{name: "impair without fix", flag: lending.TfLoanImpair, jump: 60, withdraw: jtx.TesSUCCESS},
		{name: "impair after 60s", fix: true, flag: lending.TfLoanImpair, jump: 60, withdraw: "tecTOO_SOON"},
		{name: "impair after 90s", fix: true, flag: lending.TfLoanImpair, jump: 90, withdraw: "tecTOO_SOON"},
		{name: "impair after 120s", fix: true, flag: lending.TfLoanImpair, jump: 120, withdraw: "tecTOO_SOON"},
		{name: "default after 60s", fix: true, flag: lending.TfLoanDefault, jump: 60, withdraw: "tecTOO_SOON"},
		{name: "default after 90s", fix: true, flag: lending.TfLoanDefault, jump: 90, withdraw: "tecTOO_SOON"},
		{name: "default after 120s", fix: true, flag: lending.TfLoanDefault, jump: 120, withdraw: "tecTOO_SOON"},
		{name: "default after a stall past the buffer", fix: true, flag: lending.TfLoanDefault, jump: 130, withdraw: jtx.TesSUCCESS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gap := legacyRedemptionBuffer
			if tc.fix {
				gap = grace + redemptionBuffer
			}
			f := newClosedEndedLoanFixtureWith(t, 600+gap, scheduleAmendments(tc.fix)...)
			env := f.env
			env.CloseToParentCloseTime(f.submission + 1)
			loanKey := keylet.Loan(f.brokerKey, 1)
			dueDate := f.redemption - gap
			jtx.RequireTxSuccess(t, env.Submit(closedEndedLoanSet(t, f, dueDate-env.NowRipple(), func(loan *lending.LoanSet) {
				period := grace
				loan.GracePeriod = &period
			})))
			manage := func() string {
				txn := lending.NewLoanManage(f.owner.Address, hex.EncodeToString(loanKey.Key[:]))
				txn.SetFlags(tc.flag)
				return env.Submit(txn).Code
			}

			boundary := dueDate
			if tc.flag == lending.TfLoanDefault {
				boundary += grace
			}
			env.CloseToParentCloseTime(boundary)
			require.Equal(t, "tecTOO_SOON", manage())

			env.CloseToParentCloseTime(boundary + tc.jump)
			withdraw := env.Submit(vault.NewVaultWithdraw(f.owner.Address, f.vaultID, tx.NewXRPAmount(1_000_000)))
			require.Equal(t, tc.withdraw, withdraw.Code)
			require.Equal(t, jtx.TesSUCCESS, manage())
		})
	}
}
