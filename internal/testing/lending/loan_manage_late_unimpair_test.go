package lending_test

import (
	"encoding/hex"
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

const fixLendingV12 = "fixLendingProtocolV1_2"

func newLendingV12Env(t *testing.T, fix bool) *jtx.TestEnv {
	t.Helper()
	env := newCashLendingEnv(t)
	env.EnableFeature("fixCleanup3_4_0")
	setLendingV12(env, fix)
	return env
}

func setLendingV12(env *jtx.TestEnv, fix bool) {
	if fix {
		env.EnableFeature(fixLendingV12)
	} else {
		env.DisableFeature(fixLendingV12)
	}
	env.Close()
}

type impairedLateLoan struct {
	env     *jtx.TestEnv
	owner   *jtx.Account
	loanKey keylet.Keylet
	vault   keylet.Keylet
	due     uint32
}

func (l impairedLateLoan) manage(flags uint32) jtx.TxResult {
	txn := lending.NewLoanManage(l.owner.Address, hex.EncodeToString(l.loanKey.Key[:]))
	txn.SetFlags(flags)
	return l.env.Submit(txn)
}

func newImpairedLateLoan(t *testing.T, kind string, version uint8) impairedLateLoan {
	t.Helper()
	var loan impairedLateLoan
	if kind == "XRP" {
		env, owner, _, loanKey, vaultKey, _ := newCleanupLoan(t, true, true)
		loan = impairedLateLoan{env: env, owner: owner, loanKey: loanKey, vault: vaultKey}
	} else {
		f := newLoanSetAssetFixtureWithEnv(t, newLendingV12Env(t, version == vault.VaultVersionFixedPrecision), kind, true)
		f.createHolding(f.owner)
		jtx.RequireTxSuccess(t, submitLoanSet(t, f, f.borrower, f.owner, false))
		loan = impairedLateLoan{env: f.env, owner: f.owner, loanKey: keylet.Loan(f.brokerKey, 1), vault: f.vaultKey}
	}
	require.EqualValues(t, version, cleanupLoanFields(t, loan.env, loan.vault)["LEVersion"])
	loan.due = cleanupLoanFields(t, loan.env, loan.loanKey)["NextPaymentDueDate"].(uint32)
	loan.env.CloseToParentCloseTime(loan.due + 1)
	jtx.RequireTxSuccess(t, loan.manage(lending.TfLoanImpair))
	return loan
}

func TestLoanManageUnimpairLateLoan(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		version uint8
	}{
		{kind: "XRP", version: vault.VaultVersionCashBasis},
		{kind: "IOU", version: vault.VaultVersionCashBasis},
		{kind: "IOU", version: vault.VaultVersionFixedPrecision},
		{kind: "MPT", version: vault.VaultVersionFixedPrecision},
	} {
		for _, fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s version %d fix=%t", tc.kind, tc.version, fix), func(t *testing.T) {
				loan := newImpairedLateLoan(t, tc.kind, tc.version)
				setLendingV12(loan.env, fix)
				loss := cleanupLoanFields(t, loan.env, loan.vault)["LossUnrealized"]
				require.NotEmpty(t, loss)

				result := loan.manage(lending.TfLoanUnimpair)
				fields := cleanupLoanFields(t, loan.env, loan.loanKey)
				vaultFields := cleanupLoanFields(t, loan.env, loan.vault)
				require.Equal(t, loan.due, fields["NextPaymentDueDate"])
				if fix {
					jtx.RequireTxClaimed(t, result, jtx.TecNO_PERMISSION)
					require.NotZero(t, fields["Flags"].(uint32)&lending.LsfLoanImpaired)
					require.Equal(t, loss, vaultFields["LossUnrealized"])
					return
				}
				jtx.RequireTxSuccess(t, result)
				require.Zero(t, fields["Flags"].(uint32)&lending.LsfLoanImpaired)
				require.Empty(t, vaultFields["LossUnrealized"])
			})
		}
	}
}
