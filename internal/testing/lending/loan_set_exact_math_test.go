package lending_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func TestLoanSetPeriodicPaymentAtLowRates(t *testing.T) {
	wantPayment := map[bool]string{false: "173282049.1136781497", true: "173282049.0613969493"}
	for _, version := range []uint8{vault.VaultVersionCashBasis, vault.VaultVersionFixedPrecision} {
		for _, fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("version %d %s", version, lendingFixName(fix)), func(t *testing.T) {
				f := newIOUBroker(t, newVersionedLendingEnv(t, version), iouBrokerOptions{
					scale: 2, funds: 20_000_000_000, deposit: 10_000_000_000, cover: 100,
				})
				require.EqualValues(t, version, decodeLendingEntry(t, f.env, f.vaultKey)["LEVersion"])
				setLendingV12(f.env, fix)

				rate, payments, interval, grace := uint32(60), uint32(30), uint32(60), uint32(60)
				jtx.RequireTxSuccess(t, submitConfiguredLoanSet(t, f, "5198461379.86", func(loan *lending.LoanSet) {
					loan.InterestRate, loan.PaymentTotal = &rate, &payments
					loan.PaymentInterval, loan.GracePeriod = &interval, &grace
				}))

				loan := decodeLendingEntry(t, f.env, keylet.Loan(f.brokerKey, 1))
				require.Equal(t, wantPayment[fix], loan["PeriodicPayment"])
			})
		}
	}
}

func TestLoanSetManagementFeeRoundsDown(t *testing.T) {
	const fifteenYears = 15 * 365 * 24 * 60 * 60
	for _, version := range []uint8{vaultVersionLegacy, vault.VaultVersionCashBasis, vault.VaultVersionFixedPrecision} {
		for _, tc := range []struct {
			principal string
			payments  uint32
			wantFee   map[bool]string
		}{
			{"615000000.00667", 1, map[bool]string{false: "922407750.010004", true: "922407750.010003"}},
			{"615000000.12124", 3, map[bool]string{false: "865204168.775216", true: "865204168.775215"}},
			{"615000000.43294", 2, map[bool]string{false: "873859974.299379", true: "873859974.299379"}},
		} {
			for _, fix := range []bool{false, true} {
				t.Run(fmt.Sprintf("version %d, %d payments, %s", version, tc.payments, lendingFixName(fix)), func(t *testing.T) {
					env := newVersionedLendingEnv(t, version)
					issuer, owner, borrower := jtx.NewAccount("fee-issuer"), jtx.NewAccount("fee-owner"), jtx.NewAccount("fee-borrower")
					for _, account := range []*jtx.Account{issuer, owner, borrower} {
						env.FundAmount(account, 10_000_000_000)
					}
					usd := func(value float64) tx.Amount { return tx.NewIssuedAmountFromFloat64(value, "USD", issuer.Address) }
					for _, account := range []*jtx.Account{owner, borrower} {
						env.Trust(account, usd(100_000_000_000))
					}
					env.PayIOU(issuer, owner, issuer, "USD", 1_000_000_000)

					asset := tx.Asset{Currency: "USD", Issuer: issuer.Address}
					f := newRangeBroker(t, env, owner, borrower, asset, usd(620_000_000), func(set *lending.LoanBrokerSet) {
						rate := uint16(9_999)
						set.ManagementFeeRate = &rate
					})
					setLendingV12(env, fix)
					jtx.RequireTxSuccess(t, f.submitLoan(t, tc.principal, func(set *lending.LoanSet) {
						rate, interval := uint32(100_000), uint32(fifteenYears)/tc.payments
						set.InterestRate, set.PaymentInterval, set.PaymentTotal = &rate, &interval, &tc.payments
					}))
					loan := decodeLendingEntry(t, env, keylet.Loan(f.brokerKey.Key, 1))
					require.Equal(t, tc.wantFee[fix], loan["ManagementFeeOutstanding"])
				})
			}
		}
	}
}
