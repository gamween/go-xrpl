package lending_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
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
