package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"
)

// codecBench measures a codec call through the worker pool, IPC included
// (COLLAB_CODEC_BENCH=<fixtures.json>), and how calls on different
// documents overlap across workers.
func codecBench(pool *CodecPool, path string, workers int) {
	raw, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	var f struct {
		Docs []struct {
			Name   string  `json:"name"`
			YState *string `json:"ystate"`
		} `json:"docs"`
		Heavy string `json:"heavyWriteContent"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		panic(err)
	}
	q := func(xs []float64, p float64) float64 {
		sort.Float64s(xs)
		return xs[min(len(xs)-1, int(p*float64(len(xs))))]
	}
	seen := map[int]bool{}
	for _, d := range f.Docs {
		if d.YState == nil || seen[len(*d.YState)/4000] {
			continue
		}
		seen[len(*d.YState)/4000] = true
		var xs []float64
		for i := 0; i < 21; i++ {
			t := time.Now()
			var out struct{ Markdown string }
			if err := pool.Call("markdown", map[string]any{"state": *d.YState}, &out); err != nil {
				panic(err)
			}
			if i > 0 {
				xs = append(xs, float64(time.Since(t).Microseconds())/1000)
			}
		}
		fmt.Printf(`{"op":"markdown","name":%q,"state_b64_bytes":%d,"p50_ms":%.2f,"p95_ms":%.2f}`+"\n", d.Name, len(*d.YState), q(xs, 0.5), q(xs, 0.95))
	}
	// Raw-HTML parses (the expensive op) on N documents at once: with
	// `workers` workers they overlap instead of queueing.
	for _, n := range []int{1, workers} {
		var wg sync.WaitGroup
		t := time.Now()
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var out struct{ State string }
				if err := pool.Call("create", map[string]any{"markdown": f.Heavy}, &out); err != nil {
					panic(err)
				}
			}()
		}
		wg.Wait()
		fmt.Printf(`{"op":"create 64K raw HTML","concurrent":%d,"wall_ms":%d}`+"\n", n, time.Since(t).Milliseconds())
	}
}
