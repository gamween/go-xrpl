package lending_test

import (
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

func TestVaultDepositChargeAtFractionalSharePrice(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withoutFix bool
		left       string
		total      string
	}{
		{"rounded up with fixLendingProtocolV1_2", false, "0", "3005"},
		{"rounded to nearest without fixLendingProtocolV1_2", true, "1", "3004"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVaultLoanFixture(t, vaultLoanScenario{
				kind: "MPT", deposits: []int64{4_000}, principal: 1_000, withoutFix: tc.withoutFix,
			})
			f.defaultLoan()
			depositor := f.holders[0]
			f.fund(depositor, 5)
			require.Equal(t, "3000", f.assetsTotal())
			require.Equal(t, uint64(4_000), f.shares(depositor))

			jtx.RequireTxSuccess(t, f.env.Submit(vault.NewVaultDeposit(depositor.Address, f.vaultID, f.amount(5, 0))))
			require.Equal(t, uint64(4_006), f.shares(depositor))
			require.Equal(t, tc.total, f.assetsTotal())
			require.Equal(t, tc.left, f.balance(depositor).String())
		})
	}
}

func TestSoleHolderEmptiesVaultGrownByLateInterest(t *testing.T) {
	withdraw := func(f *vaultLoanFixture, holder *jtx.Account) tx.Transaction {
		return vault.NewVaultWithdraw(holder.Address, f.vaultID, f.shareAmount(f.shares(holder)))
	}
	clawback := func(f *vaultLoanFixture, holder *jtx.Account) tx.Transaction {
		return vault.NewVaultClawback(f.issuer.Address, f.vaultID, holder.Address)
	}
	const higher, lower = int64(8_999_999_999_999_942), int64(8_999_999_999_999_916)
	const higherTotal, lowerTotal = "1367945414764070474", "1367945414764066518"
	const (
		neverFixed = iota
		fixedBeforeExit
		fixedFromTheLoan
	)
	for _, tc := range []struct {
		name    string
		deposit int64
		total   string
		exit    func(*vaultLoanFixture, *jtx.Account) tx.Transaction
		fix     int
		want    ter.Result
	}{
		{"withdraw", higher, higherTotal, withdraw, fixedBeforeExit, ter.TesSUCCESS},
		{"clawback", higher, higherTotal, clawback, fixedBeforeExit, ter.TesSUCCESS},
		{"clawback of a lower total", lower, lowerTotal, clawback, fixedBeforeExit, ter.TesSUCCESS},
		{"withdraw with fixLendingProtocolV1_2 from the loan", higher, "27000198344748759", withdraw, fixedFromTheLoan, ter.TesSUCCESS},
		{"clawback with fixLendingProtocolV1_2 from the loan", higher, "27000198344748759", clawback, fixedFromTheLoan, ter.TesSUCCESS},
		{"clawback of a lower total with fixLendingProtocolV1_2 from the loan", lower, "27000198344748681", clawback, fixedFromTheLoan, ter.TesSUCCESS},
		{"withdraw without fixLendingProtocolV1_2", higher, higherTotal, withdraw, neverFixed, ter.TecINSUFFICIENT_FUNDS},
		{"clawback without fixLendingProtocolV1_2", higher, higherTotal, clawback, neverFixed, ter.TecINTERNAL},
		{"clawback of a lower total without fixLendingProtocolV1_2", lower, lowerTotal, clawback, neverFixed, ter.TecINVARIANT_FAILED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const installments, twoYears = uint32(150), uint32(2 * 365 * 24 * 60 * 60)
			f := newVaultLoanFixture(t, vaultLoanScenario{
				version: vault.VaultVersionFixedPrecision, kind: "MPT",
				deposits: []int64{tc.deposit}, withoutFix: tc.fix != fixedFromTheLoan,
				terms: func(loan *lending.LoanSet) {
					interval, payments, lateRate := uint32(60), installments, uint32(100_000)
					loan.PaymentInterval, loan.PaymentTotal, loan.LateInterestRate = &interval, &payments, &lateRate
				},
			})
			f.fund(f.borrower, 2_000_000_000_000_000_000)
			start, ok := decodeLendingEntry(t, f.env, f.loanKey)["StartDate"].(uint32)
			require.True(t, ok)
			f.env.CloseToParentCloseTime(start + twoYears + 10)
			for range installments {
				f.payLoan(f.amount(30_000_000_000_000_000, 0), lending.TfLoanLatePayment)
				f.env.Close()
			}
			holder := f.holders[0]
			require.Equal(t, uint64(tc.deposit), f.shares(holder))
			require.Equal(t, tc.total, f.assetsTotal())

			setLendingV12(f.env, tc.fix != neverFixed)
			require.Equal(t, tc.want.String(), f.env.Submit(tc.exit(f, holder)).Code)
			wantTotal, wantShares := "0", uint64(0)
			if tc.want != ter.TesSUCCESS {
				wantTotal, wantShares = tc.total, uint64(tc.deposit)
			}
			require.Equal(t, wantTotal, f.assetsTotal())
			require.Equal(t, wantShares, f.shares(holder))
		})
	}
}

func TestVaultWithdrawSharesPaysBaseGridRoundedDown(t *testing.T) {
	for name, withoutFix := range map[string]bool{
		"with fixLendingProtocolV1_2": false, "without fixLendingProtocolV1_2": true,
	} {
		t.Run(name, func(t *testing.T) {
			f := newVaultLoanFixture(t, vaultLoanScenario{
				version: vault.VaultVersionFixedPrecision, kind: "IOU",
				deposits: []int64{1_000}, withoutFix: withoutFix,
				terms: func(loan *lending.LoanSet) {
					interval, rate := uint32(60*60), uint32(10_000)
					loan.PaymentInterval, loan.InterestRate = &interval, &rate
				},
			})
			f.fund(f.borrower, 1_001)
			f.payLoan(f.amount(1_001, 0), 0)
			f.env.CloseToParentCloseTime(f.redemption + 1)
			holder := f.holders[0]
			require.Equal(t, "1000.011416", f.assetsTotal())
			require.Equal(t, uint64(1_000_000_000), f.shares(holder))

			const redeemed = 50_000
			jtx.RequireTxSuccess(t, f.env.Submit(vault.NewVaultWithdraw(holder.Address, f.vaultID, f.shareAmount(redeemed))))
			require.Equal(t, "999.961416", f.assetsTotal())
			require.Equal(t, uint64(1_000_000_000-redeemed), f.shares(holder))
		})
	}
}
