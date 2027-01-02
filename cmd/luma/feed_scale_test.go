package main

import (
	"encoding/json"
	"testing"
)

func TestRatingFeedScale(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   float64
	}{
		{`"score":4.25`, 4.25}, {`"score":4.25,"max":5`, 8.5}, {`"score":4.25,"max":10`, 4.25},
		{`"score":0,"max":5`, 0}, {`"score":5.1,"max":5`, -1}, {`"score":1,"max":null`, -1},
		{`"score":1,"max":0`, -1}, {`"score":1,"max":4`, -1}, {`"score":1,"max":"5"`, -1},
	} {
		var got candidateRatings
		err := json.Unmarshal([]byte(`[{"source":"Review",`+tc.fields+`}]`), &got)
		if tc.want < 0 {
			if err == nil {
				t.Errorf("accepted %s", tc.fields)
			}
			continue
		}
		if err != nil || len(got) != 1 || got[0].Score != tc.want {
			t.Fatalf("%s: %v %v", tc.fields, got, err)
		}
		b, err := json.Marshal(got)
		if err != nil || json.Unmarshal(b, &got) != nil || got[0].Score != tc.want {
			t.Fatal("unstable normalization")
		}
	}
}
