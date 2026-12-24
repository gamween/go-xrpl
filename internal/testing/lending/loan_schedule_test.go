package lending_test

import (
	"encoding/hex"
	"strings"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/protocol"
)

const oneYear = protocol.SecondsInYear

var vaultVersions = map[string]uint8{
	"legacy": vaultVersionLegacy, "cash basis": vault.VaultVersionCashBasis, "fixed precision": vault.VaultVersionFixedPrecision,
}

func withManagementFeeRate(rate uint16) func(*lending.LoanBrokerSet) {
	return func(set *lending.LoanBrokerSet) { set.ManagementFeeRate = &rate }
}

func (f *rangeFixture) pay(t *testing.T, loan keylet.Keylet, drops int64, flags uint32) {
	t.Helper()
	pay := lending.NewLoanPay(f.borrower.Address, strings.ToUpper(hex.EncodeToString(loan.Key[:])), tx.NewXRPAmount(drops))
	pay.SetFlags(flags)
	jtx.RequireTxSuccess(t, f.env.Submit(pay))
	f.env.Close()
}

func requireLoanOwes(t *testing.T, env *jtx.TestEnv, loan keylet.Keylet, value, principal string, fee any) {
	t.Helper()
	fields := decodeLendingEntry(t, env, loan)
	assertLendingField(t, "Loan", fields, "TotalValueOutstanding", value)
	assertLendingField(t, "Loan", fields, "PrincipalOutstanding", principal)
	assertLendingField(t, "Loan", fields, "ManagementFeeOutstanding", fee)
}

func TestLoanPayKeepsValueOnSchedule(t *testing.T) {
	for name, version := range vaultVersions {
		for _, tc := range []struct {
			fix        bool
			value, fee string
		}{
			{true, "881", "2"},
			{false, "880", "1"},
		} {
			t.Run(name+"/"+lendingFixName(tc.fix), func(t *testing.T) {
				f := newXRPRangeBroker(t, version, 9_000_000_000_000, withManagementFeeRate(10_000))
				f.setLendingFix(t, tc.fix, version)
				jtx.RequireTxSuccess(t, f.submitLoan(t, "1333", func(set *lending.LoanSet) {
					rate, interval, payments := uint32(150), oneYear, uint32(20)
					set.InterestRate, set.PaymentInterval, set.PaymentTotal = &rate, &interval, &payments
				}))
				loan := keylet.Loan(f.brokerKey.Key, 1)
				for range 7 {
					f.pay(t, loan, 68, 0)
				}
				requireLoanOwes(t, f.env, loan, tc.value, "871", tc.fee)
			})
		}
	}
}
