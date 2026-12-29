package offer

import (
	"fmt"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/tx/payment"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/stretchr/testify/require"
)

type persistentRecorder struct {
	*offerMPTLedgerView
	persistent map[[32]byte]bool
}

func (v *persistentRecorder) MarkPersistent(key [32]byte) { v.persistent[key] = true }

func TestFailedCrossingKeepsOnlyStaleRemovalsPersistent(t *testing.T) {
	for _, code := range []ter.Result{ter.TecPATH_DRY, ter.TecPATH_PARTIAL, ter.TefEXCEPTION, ter.TelFAILED_PROCESSING, ter.TecFAILED_PROCESSING} {
		for _, selfCrossed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s selfCrossed=%t", code, selfCrossed), func(t *testing.T) {
				base := newOfferMPTLedgerView()
				fixture := putSponsoredOffer(t, base, [20]byte{1}, [20]byte{2})
				key := fixture.offerKey.Key
				flow := payment.FlowCrossResult{
					Result:            code,
					RemovableOffers:   map[[32]byte]bool{key: true},
					SelfCrossedOffers: map[[32]byte]bool{key: selfCrossed},
				}
				for _, cancel := range []bool{false, true} {
					view := &persistentRecorder{offerMPTLedgerView: newOfferMPTLedgerView(), persistent: map[[32]byte]bool{}}
					putSponsoredOffer(t, view.offerMPTLedgerView, [20]byte{1}, [20]byte{2})
					sb, sbCancel := payment.NewPaymentSandbox(view), payment.NewPaymentSandbox(view)
					failedCrossingResult(sb, sbCancel, &flow, false)
					applied := sb
					if cancel {
						applied = sbCancel
					}
					require.NoError(t, applied.ApplyToView(view))
					exists, err := view.Exists(fixture.offerKey)
					require.NoError(t, err)
					require.False(t, exists)
					require.Equal(t, !selfCrossed, view.persistent[key], "cancel sandbox %t", cancel)
				}
			})
		}
	}
}
