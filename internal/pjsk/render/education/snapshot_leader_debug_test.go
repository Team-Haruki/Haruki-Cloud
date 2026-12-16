package education

import (
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/snapshot"
	"haruki-cloud/utils/logger"
)

// rawReadCountingSnapshot counts whole-document reads.
type rawReadCountingSnapshot struct {
	snapshot.Snapshot
	reads int
}

func (s *rawReadCountingSnapshot) RawBytes() ([]byte, error) {
	s.reads++
	return s.Snapshot.RawBytes()
}

func (s *rawReadCountingSnapshot) RawBytesView() ([]byte, error) {
	s.reads++
	return snapshot.RawBytesView(s.Snapshot)
}

func TestLeaderCountDebugSummaryReadsSnapshotOnlyAtDebugLevel(t *testing.T) {
	previous := logger.GetGlobalLogLevel()
	t.Cleanup(func() { logger.SetGlobalLogLevel(previous) })

	for _, tc := range []struct {
		level string
		reads int
	}{{"info", 0}, {"debug", 1}} {
		t.Run(tc.level, func(t *testing.T) {
			logger.SetGlobalLogLevel(tc.level)
			counting := &rawReadCountingSnapshot{Snapshot: mustSnapshot(t, map[string]any{
				"now":          12345,
				"userGamedata": map[string]any{"userId": 1001, "name": "tester", "deck": 1},
				"userDecks":    []map[string]any{{"deckId": 1, "leader": 1, "member1": 1, "member2": 1, "member3": 1, "member4": 1, "member5": 1}},
				"userCards":    []map[string]any{{"cardId": 1, "level": 1}},
				"userCharacterMissionV2Statuses": []map[string]any{
					{"parameterGroupId": 101, "seq": 1, "characterId": 2},
				},
			})}
			controller := NewController(nil, nil, counting, renderregion.JP)
			controller.RegisterSource(&testSource{region: renderregion.JP, leaderRequirements: []LeaderMissionRequirement{{Seq: 1, Requirement: 3}}})

			if _, err := controller.BuildLeaderCountRequestFromSnapshot(LeaderCountQuery{Region: renderregion.JP}); err != nil {
				t.Fatalf("BuildLeaderCountRequestFromSnapshot() error = %v", err)
			}
			if counting.reads != tc.reads {
				t.Fatalf("whole-snapshot reads at %s = %d, want %d", tc.level, counting.reads, tc.reads)
			}
		})
	}
}
