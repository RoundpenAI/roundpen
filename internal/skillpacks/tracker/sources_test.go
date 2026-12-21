package tracker

import (
	"os"
	"testing"
	"time"
)

func TestLiveSources(t *testing.T) {
	if os.Getenv("TRACKER_LIVE_TEST") != "1" {
		t.Skip("public sources")
	}
	for sku := range sources {
		t.Run(sku, func(t *testing.T) {
			t.Parallel()
			f := newFeed(sku)
			r, err := f.get(t.Context(), time.Now())
			if err != nil || len(r.Items) == 0 {
				t.Fatal(err)
			}
			t.Log(len(r.Items), r.Items[0].Date, r.Items[0].Title)
		})
	}
}
