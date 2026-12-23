package amendment

import (
	"fmt"
	"testing"
)

func TestFinal340AmendmentsSupported(t *testing.T) {
	for name, id := range map[string]string{
		"fixCleanup3_4_0":     "98433DD001A5737F773D74F8CA2A25A065089C73B2E611C760BAF369E4FECA76",
		"LendingProtocolV1_1": "A360E2BFD775A5B0DCE1C36C16DF31B72735A57584FD163655D2F9564F8E7AC8",
	} {
		feature := FeatureByName(name)
		if feature == nil {
			t.Fatalf("missing %s", name)
		}
		if fmt.Sprintf("%X", feature.ID) != id || feature.Supported != SupportedYes || feature.Vote != VoteDefaultNo || !AllSupportedRules().Enabled(feature.ID) || GenesisRules().Enabled(feature.ID) {
			t.Errorf("incorrect final support for %s: %+v", name, feature)
		}
	}
}

func TestUnreleasedAmendmentsUnsupported(t *testing.T) {
	for name, id := range map[string]string{
		"LendingProtocolV1_3":    "507BA03C5CCB3ED25750CB0832982F61EB4791F95047E5024B5DDC3D77140142",
		"fixLendingProtocolV1_2": "B7CAB22FFD23A42CC1863FD2DC2D9B2B396E71B94CD3460654B9C562F24190BF",
		"fixCleanup3_5_1":        "7EF42E457C725FFFB5417DA2745A603499424A1030837A5C84678F6E2D5F87EE",
	} {
		t.Run(name, func(t *testing.T) {
			feature := FeatureByName(name)
			if feature == nil {
				t.Fatal("not registered")
			}
			if got := fmt.Sprintf("%X", feature.ID); got != id {
				t.Errorf("ID = %s, want %s", got, id)
			}
			if feature.Supported != SupportedNo || feature.Vote != VoteDefaultNo {
				t.Errorf("support = %v, vote = %v, want %v, %v", feature.Supported, feature.Vote, SupportedNo, VoteDefaultNo)
			}
			if AllSupportedRules().Enabled(feature.ID) || GenesisRules().Enabled(feature.ID) {
				t.Error("enabled by the supported or genesis rules")
			}
		})
	}
}
