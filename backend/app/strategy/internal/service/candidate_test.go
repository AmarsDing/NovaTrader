package service

import (
	"encoding/json"
	"testing"

	v1 "server/api/strategy/v1"
	"server/app/strategy/internal/biz"

	kjson "github.com/go-kratos/kratos/v2/encoding/json"
	"google.golang.org/protobuf/proto"
)

func TestCandidateFinalScorePresence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		score *float64
		want  string
	}{
		{"unscored", nil, ""},
		{"zero", proto.Float64(0), "0"},
		{"scored", proto.Float64(96.3371), "96.3371"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := candidateToPB(biz.Candidate{FinalScore: tc.score})
			wire, err := proto.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			var decoded v1.Candidate
			if err := proto.Unmarshal(wire, &decoded); err != nil {
				t.Fatal(err)
			}
			payload, err := kjson.MarshalOptions.Marshal(&decoded)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(payload, &fields); err != nil {
				t.Fatal(err)
			}
			if got := string(fields["finalScore"]); got != tc.want {
				t.Errorf("finalScore = %q, want %q", got, tc.want)
			}
		})
	}
}
