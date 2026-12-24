package lending_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

var vaultVersionNames = map[uint8]string{
	vault.VaultVersionFixedPrecision: "FixedPrecision", vault.VaultVersionCashBasis: "CashBasis", 0: "Legacy",
}

func (f *vaultLoanFixture) withdrawShares(holder *jtx.Account, shares uint64) *vault.VaultWithdraw {
	f.t.Helper()
	return vault.NewVaultWithdraw(holder.Address, f.vaultID, f.shareAmount(shares))
}

func (f *vaultLoanFixture) withdrawAll(holder *jtx.Account) *vault.VaultWithdraw {
	f.t.Helper()
	return f.withdrawShares(holder, f.shares(holder))
}

func (f *vaultLoanFixture) requirePaid(holder *jtx.Account, want string) {
	f.t.Helper()
	code, paid := f.submitPaying(holder, f.withdrawAll(holder))
	require.Equal(f.t, ter.TesSUCCESS.String(), code)
	require.Equal(f.t, want, paid)
	require.Zero(f.t, f.shares(holder))
}

func forEachFullyImpairedVault(t *testing.T, run func(*testing.T, *vaultLoanFixture, bool)) {
	t.Helper()
	for version, name := range vaultVersionNames {
		for _, kind := range []string{"XRP", "MPT", "IOU"} {
			for _, withoutFix := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/fix %t", name, kind, !withoutFix), func(t *testing.T) {
					f := newVaultLoanFixture(t, vaultLoanScenario{
						version: version, kind: kind, deposits: []int64{1_000, 1_000}, withoutFix: withoutFix,
					})
					f.impairLoan()
					f.reachRedemption()
					require.Equal(t, "2000", f.assetsTotal())
					require.Equal(t, "2000", f.vault().LossUnrealized)
					require.Empty(t, f.vault().AssetsAvailable)
					run(t, f, !withoutFix)
				})
			}
		}
	}
}

func TestVaultFullyImpairedDefault(t *testing.T) {
	forEachFullyImpairedVault(t, func(t *testing.T, f *vaultLoanFixture, _ bool) {
		f.defaultImpairedLoan()
		f.deleteLoan()
		require.Equal(t, "0", f.assetsTotal())
		require.Empty(t, f.vault().LossUnrealized)
		for _, holder := range f.holders {
			f.requirePaid(holder, "0")
		}
		f.deleteEmptyVault()
	})
}

func TestVaultFullyImpairedRedemption(t *testing.T) {
	forEachFullyImpairedVault(t, func(t *testing.T, f *vaultLoanFixture, fix bool) {
		first, second := f.holders[0], f.holders[1]
		repay := func() {
			f.payLoan(f.amount(2_000, 0), lending.TfLoanLatePayment)
			f.deleteLoan()
			require.Equal(t, "2000", f.assetsTotal())
			require.Empty(t, f.vault().LossUnrealized)
		}
		if !fix {
			f.requirePaid(first, "0")
			repay()
			f.requirePaid(second, "2000")
			f.deleteEmptyVault()
			return
		}
		f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawAll(first))
		f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawShares(first, f.shares(first)/2))
		if !f.asset.IsNative() {
			f.requireRefused(ter.TecPRECISION_LOSS, f.returnAllToIssuer(first))
			f.requireRefused(ter.TecPRECISION_LOSS, f.clawback(f.issuer, first, nil))
		}
		repay()
		f.requirePaid(second, "1000")
		f.requirePaid(first, "1000")
		f.deleteEmptyVault()
	})
}
