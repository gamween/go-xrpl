package invariants

import (
	"strconv"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/LeJamon/go-xrpl/protocol"
	"github.com/stretchr/testify/require"
)

func TestValidLoanLateLoanKeepsItsImpairment(t *testing.T) {
	const now, interval = uint32(5_000), uint32(5)
	loan := func(flags, remaining, due uint32) []byte {
		fields := loanInvariantMap(flags, remaining)
		fields["PaymentInterval"] = interval
		fields["NextPaymentDueDate"] = due
		fields["PeriodicPayment"] = "50"
		fields["PrincipalOutstanding"] = strconv.Itoa(30 * int(remaining))
		fields["TotalValueOutstanding"] = strconv.Itoa(50 * int(remaining))
		if remaining == 0 {
			for _, field := range []string{"NextPaymentDueDate", "PrincipalOutstanding", "TotalValueOutstanding"} {
				delete(fields, field)
			}
		}
		return mustEncode(t, fields)
	}
	impaired := loan(entry.LsfLoanImpaired, 3, now-15)
	late, unimpaired := loan(0, 2, now-5), loan(0, 3, now-15)

	for _, tc := range []struct {
		name       string
		txType     TxType
		after      []byte
		cashBasis  bool
		withoutFix bool
		violation  bool
	}{
		{name: "payment leaves the loan late", txType: protocol.TxTypeLoanPay, after: late, violation: true},
		{name: "broker unimpairs a late loan", txType: protocol.TxTypeLoanManage, after: unimpaired, violation: true},
		{name: "next payment due now", txType: protocol.TxTypeLoanPay, after: loan(0, 2, now)},
		{name: "payment brings the loan up to date", txType: protocol.TxTypeLoanPay, after: loan(0, 1, now+5)},
		{name: "payment pays the loan off", txType: protocol.TxTypeLoanPay, after: loan(0, 0, 0)},
		{name: "still impaired", txType: protocol.TxTypeLoanPay, after: loan(entry.LsfLoanImpaired, 2, now-5)},
		{name: "payment on a cash basis vault", txType: protocol.TxTypeLoanPay, after: late, cashBasis: true},
		{name: "payment without the fix", txType: protocol.TxTypeLoanPay, after: late, withoutFix: true},
		{name: "broker without the fix", txType: protocol.TxTypeLoanManage, after: unimpaired, withoutFix: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			features := [][32]byte{
				amendment.FeatureLendingProtocol, amendment.FeatureLendingProtocolV1_1, amendment.FeatureFixCleanup3_4_0,
			}
			if !tc.withoutFix {
				features = append(features, amendment.FeatureFixLendingProtocolV1_2)
			}
			vaultFields := loanScheduleVaultMap(nil)
			vaultFields["LEVersion"] = vault.VaultVersionFixedPrecision
			if tc.cashBasis {
				vaultFields["LEVersion"] = vault.VaultVersionCashBasis
			}
			view := mapView{data: map[[32]byte][]byte{
				keylet.LoanBrokerByID(mustDecodeKey(t, strings.Repeat("1", 64))).Key: mustEncode(t, loanBrokerInvariantMap(1, "90")),
				keylet.VaultByID(mustDecodeKey(t, strings.Repeat("2", 64))).Key:      mustEncode(t, vaultFields),
			}}
			violation := checkValidLoanForTx(vvTx{txType: tc.txType}, TesSUCCESS,
				[]InvariantEntry{{EntryType: entry.TypeLoan, Before: impaired, After: tc.after}},
				WithParentCloseTime(view, now), amendment.NewRules(features))
			if !tc.violation {
				require.Nil(t, violation)
				return
			}
			require.NotNil(t, violation)
			require.Contains(t, violation.Message, "impairment cleared while the loan is late")
		})
	}
}
