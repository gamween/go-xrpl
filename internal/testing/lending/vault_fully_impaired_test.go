package lending_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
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
