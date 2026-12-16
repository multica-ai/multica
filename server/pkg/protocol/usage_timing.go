package protocol

// UsageTiming describes a whole run, only when its output could be timed.
// Never pair a partial duration with a complete token count.
type UsageTiming struct {
	GenerationDurationMs int64 `json:"generation_duration_ms"`
	TTFTMsSum            int64 `json:"ttft_ms_sum"`
	TTFTSampleCount      int64 `json:"ttft_sample_count"`
}

// Usable rejects buffered bursts and implausible rates without dropping usage.
func (m *UsageTiming) Usable(tokens int64) bool {
	return m != nil && tokens > 0 && m.GenerationDurationMs >= 200 &&
		float64(tokens)/float64(m.GenerationDurationMs) <= 2 &&
		m.TTFTMsSum >= 0 && m.TTFTSampleCount > 0
}
