package engine

import (
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	txcore "github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/keylet"
)

type persistentDeleteTx struct {
	*txcore.BaseTx
	erase  []keylet.Keylet
	record []keylet.Keylet
	code   ter.Result
}

func (tx persistentDeleteTx) Apply(ctx *txcore.ApplyContext) ter.Result {
	for _, key := range tx.erase {
		if err := ctx.View.Erase(key); err != nil {
			return ter.TefINTERNAL
		}
	}
	for _, key := range tx.record {
		txcore.MarkPersistent(ctx.View, key.Key)
	}
	return tx.code
}

func cleanup351Engine(view *recordingBaseView, fix351 bool) *Engine {
	rules := amendment.NewRulesBuilder().FromPreset(amendment.PresetAllSupported).
		DisableByName("fixCleanup3_5_1")
	if fix351 {
		rules.EnableByName("fixCleanup3_5_1")
	}
	return NewEngine(view, txcore.EngineConfig{
		BaseFee:                   10,
		LedgerSequence:            100,
		Rules:                     rules.Build(),
		SkipSignatureVerification: true,
	})
}

func requireRecoveryEntry(t *testing.T, view *recordingBaseView, key keylet.Keylet, want bool) {
	t.Helper()
	data, err := view.Read(key)
	if err != nil {
		t.Fatalf("Read %x: %v", key.Key, err)
	}
	if got := data != nil; got != want {
		t.Fatalf("entry %x in the ledger: got %t, want %t", key.Key, got, want)
	}
}

func TestTecKeepsRecordedOfferDeletes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     ter.Result
		recorded bool
		keptOff  bool
		keptOn   bool
	}{
		{name: "killed", code: ter.TecKILLED, recorded: true},
		{name: "oversize", code: ter.TecOVERSIZE, recorded: true},
		{name: "expired", code: ter.TecEXPIRED, recorded: true, keptOff: true},
		{name: "incomplete", code: ter.TecINCOMPLETE, recorded: true, keptOff: true},
		{name: "other tec", code: ter.TecPATH_PARTIAL, recorded: true, keptOff: true},
		{name: "killed, not recorded", code: ter.TecKILLED, keptOn: true},
		{name: "other tec, not recorded", code: ter.TecPATH_PARTIAL, keptOff: true, keptOn: true},
	} {
		for _, fix351 := range []bool{false, true} {
			name, kept := tc.name+", amendment off", tc.keptOff
			if fix351 {
				name, kept = tc.name+", amendment on", tc.keptOn
			}
			t.Run(name, func(t *testing.T) {
				view := newRecordingBaseView()
				sponsorKey := fundRecoveryAccount(t, view, 1_000_000, 1)
				ownerID, offerKey := putRecoverySponsoredOffer(t, view, true)
				txn := persistentDeleteTx{BaseTx: recoveryTx(10, 1), erase: []keylet.Keylet{offerKey}, code: tc.code}
				if tc.recorded {
					txn.record = txn.erase
				}

				result := cleanup351Engine(view, fix351).Apply(txn)
				if result.Result != tc.code || !result.Applied {
					t.Fatalf("result/applied: got %s/%v, want %s/true", result.Result, result.Applied, tc.code)
				}
				requireRecoveryEntry(t, view, offerKey, kept)

				want := uint32(0)
				if kept {
					want = 1
				}
				if got := readRecoveryAccount(t, view, keylet.Account(ownerID)).OwnerCount; got != want {
					t.Fatalf("owner count: got %d, want %d", got, want)
				}
				if got := readRecoveryAccount(t, view, sponsorKey).SponsoringOwnerCount; got != want {
					t.Fatalf("sponsoring owner count: got %d, want %d", got, want)
				}
			})
		}
	}
}

func putRecoveryAMMTrustLine(t *testing.T, view *recordingBaseView) keylet.Keylet {
	t.Helper()
	ammID, holderID := [20]byte{1}, [20]byte{2}
	line := keylet.Line(ammID, holderID, "USD")
	for _, account := range []struct {
		id    [20]byte
		ammID [32]byte
	}{{id: ammID, ammID: [32]byte{9}}, {id: holderID}} {
		data, err := state.SerializeAccountRoot(&state.AccountRoot{
			Account:    state.EncodeAccountIDSafe(account.id),
			Balance:    1_000_000_000,
			Sequence:   1,
			OwnerCount: 1,
			AMMID:      account.ammID,
		})
		if err != nil {
			t.Fatalf("SerializeAccountRoot: %v", err)
		}
		if err := view.Insert(keylet.Account(account.id), data); err != nil {
			t.Fatalf("Insert account: %v", err)
		}
		if _, err := state.DirInsert(view, keylet.OwnerDir(account.id), line.Key, false, func(dir *state.DirectoryNode) {
			dir.Owner = account.id
		}); err != nil {
			t.Fatalf("DirInsert owner: %v", err)
		}
	}
	data, err := state.SerializeRippleState(&state.RippleState{
		Balance:   state.NewIssuedAmountFromValue(0, 0, "USD", state.AccountOneAddress),
		LowLimit:  state.NewIssuedAmountFromValue(0, 0, "USD", state.EncodeAccountIDSafe(ammID)),
		HighLimit: state.NewIssuedAmountFromValue(100, 0, "USD", state.EncodeAccountIDSafe(holderID)),
		Flags:     state.LsfHighReserve,
	})
	if err != nil {
		t.Fatalf("SerializeRippleState: %v", err)
	}
	if err := view.Insert(line, data); err != nil {
		t.Fatalf("Insert trust line: %v", err)
	}
	return line
}

func TestRecordedTrustLineDeletesSurviveOnlyIncomplete(t *testing.T) {
	for _, tc := range []struct {
		code ter.Result
		kept bool
	}{
		{code: ter.TecINCOMPLETE},
		{code: ter.TecPATH_PARTIAL, kept: true},
		{code: ter.TecOVERSIZE, kept: true},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			view := newRecordingBaseView()
			fundRecoveryAccount(t, view, 1_000_000, 1)
			line := []keylet.Keylet{putRecoveryAMMTrustLine(t, view)}

			result := cleanup351Engine(view, true).Apply(persistentDeleteTx{
				BaseTx: recoveryTx(10, 1), erase: line, record: line, code: tc.code,
			})
			if result.Result != tc.code || !result.Applied {
				t.Fatalf("result/applied: got %s/%v, want %s/true", result.Result, result.Applied, tc.code)
			}
			requireRecoveryEntry(t, view, line[0], tc.kept)
		})
	}
}

func TestReplaySkipsRecordedEntriesMissingAfterTheReset(t *testing.T) {
	view := newRecordingBaseView()
	fundRecoveryAccount(t, view, 1_000_000, 1)
	_, offerKey := putRecoverySponsoredOffer(t, view, true)

	result := cleanup351Engine(view, true).Apply(persistentDeleteTx{
		BaseTx: recoveryTx(10, 1),
		record: []keylet.Keylet{{Key: [32]byte{}}, offerKey, {Key: [32]byte{0xff}}},
		code:   ter.TecPATH_PARTIAL,
	})
	if result.Result != ter.TecPATH_PARTIAL || !result.Applied {
		t.Fatalf("result/applied: got %s/%v, want tecPATH_PARTIAL/true", result.Result, result.Applied)
	}
	requireRecoveryEntry(t, view, offerKey, false)
}

func TestReplayRejectsAnUnexpectedEntryType(t *testing.T) {
	view := newRecordingBaseView()
	accountKey := fundRecoveryAccount(t, view, 1_000_000, 1)

	result := cleanup351Engine(view, true).Apply(persistentDeleteTx{
		BaseTx: recoveryTx(10, 1), record: []keylet.Keylet{accountKey}, code: ter.TecPATH_PARTIAL,
	})
	if result.Result != ter.TefINTERNAL || result.Applied {
		t.Fatalf("result/applied: got %s/%v, want tefINTERNAL/false", result.Result, result.Applied)
	}
	if account := readRecoveryAccount(t, view, accountKey); account.Balance != 1_000_000 || account.Sequence != 1 {
		t.Fatalf("balance/sequence: got %d/%d, want 1000000/1", account.Balance, account.Sequence)
	}
}
