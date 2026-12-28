package codex

import (
	"encoding/json"
	"testing"
)

func TestHistoryUsesItemMillisecondsBeforeTurnSeconds(t *testing.T) {
	var sample turn
	if err := json.Unmarshal([]byte(`{
 "startedAt":1798186131,"completedAt":1798186152,"durationMs":20729,"status":"completed",
 "items":[
 {"type":"userMessage","startedAtMs":1798186131123,"content":[{"type":"text","text":"a"}]},
 {"type":"agentMessage","phase":"commentary","text":"checking","completedAtMs":1798186136000},
 {"type":"userMessage","content":[{"type":"text","text":"follow up"}]},
 {"type":"agentMessage","phase":"final_answer","text":"done","completedAtMs":1798186151852}
 ]}`), &sample); err != nil {
		t.Fatal(err)
	}
	// Pagination walks the items from newest to oldest.
	got := sample.appendHistory(nil, selection{})
	if len(got) != 4 {
		t.Fatal(got)
	}
	if got[0].Intermediate || got[1].Intermediate || !got[2].Intermediate || got[3].Intermediate {
		t.Fatal("same-turn steering must not turn commentary into a final answer", got)
	}
	for i, stamp := range []int64{1798186151852, 0, 1798186136000, 1798186131123} {
		if got[i].SentAtMS != stamp || (i == 0 && got[i].DurationMS != 20729) || (i > 0 && got[i].DurationMS != 0) {
			t.Fatal(got)
		}
	}
	for i := range sample.Items {
		sample.Items[i].StartedAtMS = 0
		sample.Items[i].CompletedAtMS = 0
	}
	got = sample.appendHistory(nil, selection{})
	if got[3].SentAtMS != 1798186131000 || got[0].SentAtMS != 1798186152000 || got[2].SentAtMS != 0 || got[1].SentAtMS != 0 {
		t.Fatal(got)
	}
	sample.Status = "inProgress"
	got = sample.appendHistory(nil, selection{})
	if !got[0].Intermediate || got[0].SentAtMS != 0 || got[0].DurationMS != 0 {
		t.Fatal("fabricated completion")
	}
	sample.Status = "completed"
	sample.Items = sample.Items[:2]
	got = sample.appendHistory(nil, selection{})
	if got[0].SentAtMS != 0 || got[0].DurationMS != 0 {
		t.Fatal("commentary mislabeled as final")
	}
	for _, s := range []int64{0, -1, 1798186131000, 1 << 62} {
		if turnTimeMS(s) != 0 {
			t.Fatal(s)
		}
	}
}
