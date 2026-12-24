package lending_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	paybuilder "github.com/LeJamon/go-xrpl/internal/testing/payment"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func dustScenario(version uint8, kind string) vaultLoanScenario {
	if kind == "IOU" {
		return vaultLoanScenario{
			version: version, kind: kind, deposits: []int64{500, 500},
			coverRateMinimum: 1, coverRateLiquidation: 10, cover: 10,
		}
	}
	return vaultLoanScenario{
		version: version, kind: kind, deposits: []int64{250, 250},
		coverRateMinimum: 1_000, coverRateLiquidation: 20_000, cover: 1_000,
	}
}

func newDefaultedVault(t *testing.T, s vaultLoanScenario) *vaultLoanFixture {
	t.Helper()
	f := newVaultLoanFixture(t, s)
	f.defaultLoan()
	f.deleteLoan()
	f.reachRedemption()
	return f
}

func newLossOnlyDustVault(t *testing.T, version uint8) *vaultLoanFixture {
	t.Helper()
	f := newVaultLoanFixture(t, vaultLoanScenario{version: version, kind: "MPT", deposits: []int64{600, 400}, principal: 999})
	f.impairLoan()
	require.Equal(t, "1000", f.assetsTotal())
	require.Equal(t, "999", f.vault().LossUnrealized)
	return f
}

func (f *vaultLoanFixture) returnAllToIssuer(holder *jtx.Account) *vault.VaultWithdraw {
	f.t.Helper()
	withdraw := f.withdrawAll(holder)
	withdraw.Destination = f.issuer.Address
	return withdraw
}

func (f *vaultLoanFixture) clawback(from *jtx.Account, holder *jtx.Account, amount *tx.Amount) *vault.VaultClawback {
	claw := vault.NewVaultClawback(from.Address, f.vaultID, holder.Address)
	claw.Amount = amount
	return claw
}

func (f *vaultLoanFixture) requireRefused(want ter.Result, transaction tx.Transaction) {
	f.t.Helper()
	before, shares := f.vault(), f.holderShares()
	require.Equal(f.t, want.String(), f.env.Submit(transaction).Code)
	require.Equal(f.t, before, f.vault())
	require.Equal(f.t, shares, f.holderShares())
}

func (f *vaultLoanFixture) holderShares() []uint64 {
	f.t.Helper()
	shares := make([]uint64, len(f.holders))
	for i, holder := range f.holders {
		shares[i] = f.shares(holder)
	}
	return shares
}

func (f *vaultLoanFixture) requireDustExit(holder *jtx.Account, transaction tx.Transaction) {
	f.t.Helper()
	before := f.vault()
	code, paid := f.submitPaying(holder, transaction)
	require.Equal(f.t, ter.TesSUCCESS.String(), code)
	require.Equal(f.t, "0", paid)
	require.Equal(f.t, before, f.vault())
	require.Zero(f.t, f.shares(holder))
	require.Equal(f.t, holder == f.owner, f.hasShareToken(holder))
}

func (f *vaultLoanFixture) hasShareToken(holder *jtx.Account) bool {
	f.t.Helper()
	return f.env.LedgerEntryExists(keylet.MPTokenByID(f.vault().ShareMPTID, holder.AccountID()))
}

func TestVaultDustHoldersLeave(t *testing.T) {
	for version, versionName := range vaultVersionNames {
		for _, kind := range []string{"XRP", "MPT"} {
			t.Run(versionName+"/"+kind, func(t *testing.T) {
				f := newDefaultedVault(t, dustScenario(version, kind))
				require.Equal(t, "1", f.assetsTotal())

				f.requireDustExit(f.holders[0], f.withdrawAll(f.holders[0]))
				f.requirePaid(f.holders[1], "1")
				require.Equal(t, "0", f.assetsTotal())
				f.deleteEmptyVault()
			})
		}
	}
}

func TestVaultDustHoldersLeaveIOU(t *testing.T) {
	t.Run("FixedPrecision", func(t *testing.T) {
		f := newDefaultedVault(t, dustScenario(vault.VaultVersionFixedPrecision, "IOU"))
		require.Equal(t, "0.000001", f.assetsTotal())

		f.requireDustExit(f.holders[0], f.withdrawAll(f.holders[0]))
		f.requirePaid(f.holders[1], "0.000001")
		require.Equal(t, "0", f.assetsTotal())
		f.deleteEmptyVault()
	})
	for _, version := range []uint8{vault.VaultVersionCashBasis, 0} {
		t.Run(vaultVersionNames[version]+" pays below the vault scale", func(t *testing.T) {
			f := newDefaultedVault(t, dustScenario(version, "IOU"))
			require.Equal(t, "0.000001", f.assetsTotal())

			f.requirePaid(f.holders[0], "0.0000005")
			f.requirePaid(f.holders[1], "0.0000005")
			require.Equal(t, "0", f.assetsTotal())
			f.deleteEmptyVault()
		})
	}
}

func TestVaultDustExitLeavesValueToOtherHolders(t *testing.T) {
	for _, kind := range []string{"XRP", "MPT"} {
		t.Run(kind, func(t *testing.T) {
			s := dustScenario(vault.VaultVersionFixedPrecision, kind)
			s.deposits = []int64{334, 333, 333}
			f := newDefaultedVault(t, s)
			require.Equal(t, "2", f.assetsTotal())

			f.requireDustExit(f.holders[0], f.withdrawAll(f.holders[0]))
			f.requirePaid(f.holders[1], "1")
			require.Equal(t, "1", f.assetsTotal())
			f.requirePaid(f.holders[2], "1")
			f.deleteEmptyVault()
		})
	}
}

func TestVaultDustExitWithNonTransferableShares(t *testing.T) {
	s := dustScenario(vault.VaultVersionFixedPrecision, "MPT")
	s.vaultFlags = vault.VaultFlagShareNonTransferable
	f := newDefaultedVault(t, s)
	first, last := f.holders[0], f.holders[1]
	f.requireRefused(ter.TecNO_AUTH, paybuilder.PayIssued(first, last, f.shareAmount(f.shares(first))).Build())

	f.requireDustExit(first, f.withdrawAll(first))
	f.requirePaid(last, "1")
	f.deleteEmptyVault()
}

func TestVaultDustExitGuards(t *testing.T) {
	t.Run("MPT", func(t *testing.T) {
		f := newDefaultedVault(t, dustScenario(vault.VaultVersionFixedPrecision, "MPT"))
		holder, unit := f.holders[0], f.amount(1, 0)
		f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawShares(holder, 100))
		f.requireRefused(ter.TecPRECISION_LOSS, f.returnAllToIssuer(holder))
		f.requireRefused(ter.TecINSUFFICIENT_FUNDS, vault.NewVaultWithdraw(holder.Address, f.vaultID, unit))
		f.requireRefused(ter.TecINSUFFICIENT_FUNDS, f.clawback(f.issuer, holder, &unit))
		f.requireRefused(ter.TecNO_PERMISSION, f.clawback(f.owner, holder, nil))
	})
	t.Run("IOU", func(t *testing.T) {
		f := newDefaultedVault(t, dustScenario(vault.VaultVersionFixedPrecision, "IOU"))
		holder, halfUnit := f.holders[0], f.amount(5, -7)
		f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawShares(holder, f.shares(holder)/2))
		f.requireRefused(ter.TecPRECISION_LOSS, f.returnAllToIssuer(holder))
		f.requireRefused(ter.TecPRECISION_LOSS, vault.NewVaultWithdraw(holder.Address, f.vaultID, halfUnit))
		f.requireRefused(ter.TecPRECISION_LOSS, f.clawback(f.issuer, holder, &halfUnit))
	})
}

func TestVaultClawbackDustExit(t *testing.T) {
	for kind, unit := range map[string]string{"MPT": "1", "IOU": "0.000001"} {
		t.Run(kind, func(t *testing.T) {
			f := newDefaultedVault(t, dustScenario(vault.VaultVersionFixedPrecision, kind))
			f.requireDustExit(f.holders[0], f.clawback(f.issuer, f.holders[0], nil))
			f.requirePaid(f.holders[1], unit)
			f.deleteEmptyVault()
		})
	}
	t.Run("refused when only the loss makes the shares dust", func(t *testing.T) {
		f := newLossOnlyDustVault(t, vault.VaultVersionFixedPrecision)
		f.requireRefused(ter.TecPRECISION_LOSS, f.clawback(f.issuer, f.holders[1], nil))
	})
}

func TestVaultWithdrawIsNoDustExitUntilTheLossIsRealized(t *testing.T) {
	for version, name := range vaultVersionNames {
		t.Run(name, func(t *testing.T) {
			f := newLossOnlyDustVault(t, version)
			f.reachRedemption()
			f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawAll(f.holders[1]))

			f.defaultImpairedLoan()
			require.Equal(t, "1", f.assetsTotal())
			f.requireDustExit(f.holders[1], f.withdrawAll(f.holders[1]))
		})
	}
}

func TestVaultRefusesZeroPayoutBelowOneUnitSharePrice(t *testing.T) {
	t.Run("one share of 2998 backed by 2997 units", func(t *testing.T) {
		f := newDefaultedVault(t, vaultLoanScenario{
			version: vault.VaultVersionFixedPrecision, kind: "MPT", deposits: []int64{1_000, 1_001, 997}, principal: 1,
		})
		require.Equal(t, "2997", f.assetsTotal())
		f.requireRefused(ter.TecPRECISION_LOSS, vault.NewVaultWithdraw(f.holders[0].Address, f.vaultID, f.amount(1, 0)))
		f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawShares(f.holders[0], 1))
	})
	for _, operation := range []string{"withdraw", "clawback"} {
		for _, withoutFix := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s one unit at three quarters a share/fix %t", operation, !withoutFix), func(t *testing.T) {
				f := newDefaultedVault(t, vaultLoanScenario{
					kind: "MPT", deposits: []int64{4_000}, principal: 1_000, withoutFix: withoutFix,
				})
				holder, unit := f.holders[0], f.amount(1, 0)
				require.Equal(t, "3000", f.assetsTotal())
				var transaction tx.Transaction = vault.NewVaultWithdraw(holder.Address, f.vaultID, unit)
				if operation == "clawback" {
					transaction = f.clawback(f.issuer, holder, &unit)
				}

				if !withoutFix {
					f.requireRefused(ter.TecPRECISION_LOSS, transaction)
					return
				}
				jtx.RequireTxSuccess(t, f.env.Submit(transaction))
				require.Equal(t, "2999", f.assetsTotal())
				require.Equal(t, uint64(3_999), f.shares(holder))
			})
		}
	}
}

func TestVaultOwnerDustExitKeepsShareToken(t *testing.T) {
	s := dustScenario(vault.VaultVersionFixedPrecision, "MPT")
	s.ownerHolds = true
	for name, exit := range map[string]func(*vaultLoanFixture) tx.Transaction{
		"withdraw": func(f *vaultLoanFixture) tx.Transaction { return f.withdrawAll(f.owner) },
		"clawback": func(f *vaultLoanFixture) tx.Transaction { return f.clawback(f.issuer, f.owner, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDefaultedVault(t, s)
			f.requireDustExit(f.owner, exit(f))
			f.requirePaid(f.holders[1], "1")
			f.deleteEmptyVault()
		})
	}
}

func TestVaultHasNoDustExitWithoutFix(t *testing.T) {
	for version, name := range vaultVersionNames {
		t.Run(name, func(t *testing.T) {
			s := dustScenario(version, "MPT")
			s.withoutFix = true
			f := newDefaultedVault(t, s)
			f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawAll(f.holders[0]))
			f.requireRefused(ter.TecINVARIANT_FAILED, f.clawback(f.issuer, f.holders[0], nil))
		})
	}
}

func TestVaultZeroWithdrawDoesNotRecreateTrustLine(t *testing.T) {
	for name, withoutFix := range map[string]bool{"with fixLendingProtocolV1_2": false, "without fixLendingProtocolV1_2": true} {
		t.Run(name, func(t *testing.T) {
			f := newVaultLoanFixture(t, vaultLoanScenario{
				version: vault.VaultVersionCashBasis, kind: "IOU", deposits: []int64{2, 8}, withoutFix: withoutFix,
			})
			holder := f.holders[0]
			f.env.Trust(holder, f.amount(0, 0))
			require.False(t, f.env.TrustLineExists(holder, f.issuer, "USD"))
			f.impairLoan()
			f.reachRedemption()
			require.Equal(t, "10", f.vault().LossUnrealized)

			if withoutFix {
				before := f.vault()
				jtx.RequireTxSuccess(t, f.env.Submit(f.withdrawShares(holder, 1)))
				require.Equal(t, before, f.vault())
				require.Equal(t, uint64(1_999_999), f.shares(holder))
			} else {
				f.requireRefused(ter.TecPRECISION_LOSS, f.withdrawShares(holder, 1))
			}
			require.False(t, f.env.TrustLineExists(holder, f.issuer, "USD"))
		})
	}
}
