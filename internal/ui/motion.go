package ui

import (
	"time"

	mui "github.com/egoist/mygo/ui"
)

// Standardized motion tokens for Obsidian Liquid Glass / Frosted Porcelain.
// Spatial springs use a 0.25px Precision threshold so pixel-space sliders settle
// crisply without burning sub-pixel tail frames. NonMotion fades still run
// softly under macOS Reduce Motion, while spatial slides snap immediately.
var (
	// MotionSnappy drives sliding capsule thumbs and active nav indicators.
	MotionSnappy = mui.SpringOptions{
		Duration:  220 * time.Millisecond,
		Bounce:    0.14,
		Precision: 0.25,
	}

	// MotionMicro drives subtle color and opacity micro-transitions (hover,
	// active tint) without shifting layout geometry.
	MotionMicro = mui.Animation{
		Duration:  120 * time.Millisecond,
		Ease:      mui.EaseOut,
		NonMotion: true,
	}

	// MotionPanel drives floating overlay reveals (search dropdown).
	MotionPanel = mui.Animation{
		Duration: 170 * time.Millisecond,
		Ease:     mui.EaseOut,
	}
)
