package deltacomm

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestSynchroAndTeamPartialUpdatesPreserveProgress(t *testing.T) {
	for _, tc := range []struct {
		table, key string
		current    []Row
		put        Row
		want       []Row
	}{
		{
			"user_synchro", "_masterSynchroId",
			[]Row{{"_masterSynchroId": 1, "_level": 1, "_displayedLevel": 0, "_future": 7}, {"_masterSynchroId": 2, "_level": 2}},
			Row{"_masterSynchroId": 1, "_displayedLevel": 1},
			[]Row{{"_masterSynchroId": 1, "_level": 1, "_displayedLevel": 1, "_future": 7}, {"_masterSynchroId": 2, "_level": 2}},
		},
		{
			"user_team", "_masterTeamId",
			[]Row{{"_masterTeamId": 1, "_scoreAttackHighScore": json.Number("9007199254740993"), "_dimensionClearedCentralDifficulty": 40, "_future": 7}, {"_masterTeamId": 2, "_waveBattleHighScore": 100}},
			Row{"_masterTeamId": 1, "_dimensionClearedCentralDifficulty": 50},
			[]Row{{"_masterTeamId": 1, "_scoreAttackHighScore": json.Number("9007199254740993"), "_dimensionClearedCentralDifficulty": 50, "_future": 7}, {"_masterTeamId": 2, "_waveBattleHighScore": 100}},
		},
		{
			"user_synchro_level_up_log", "_sequenceNo",
			[]Row{{"_sequenceNo": json.Number("9007199254740993"), "_masterSynchroId": 1, "_beforeLevel": 0, "_afterLevel": 1, "_future": 7}},
			Row{"_sequenceNo": json.Number("9007199254740993"), "_clientTimeStamp": 100},
			[]Row{{"_sequenceNo": json.Number("9007199254740993"), "_masterSynchroId": 1, "_beforeLevel": 0, "_afterLevel": 1, "_clientTimeStamp": 100, "_future": 7}},
		},
	} {
		t.Run(tc.table, func(t *testing.T) {
			before := CloneRows(tc.current)
			got, err := MergeTable(tc.table, tc.current, []Row{tc.put}, nil, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("partial update changed unrelated progress: %v", got)
			}
			if !reflect.DeepEqual(tc.current, before) {
				t.Fatal("merge changed its input rows")
			}
			if _, err := MergeTable(tc.table, tc.current, []Row{{tc.key: 1}, {tc.key: 1}}, nil, nil, false); err == nil {
				t.Fatal("duplicate row identities accepted")
			}
			if _, err := MergeTable(tc.table, tc.current, []Row{{"_level": 1}}, nil, nil, false); err == nil {
				t.Fatal("missing row identity accepted")
			}
		})
	}
}
