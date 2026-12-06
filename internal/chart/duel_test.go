package chart

import (
	"bytes"
	"image/png"
	"testing"
)

func TestRenderDuelCard(t *testing.T) {
	pngBytes, err := RenderDuelCard(DuelCard{
		Title:      "ДУЭЛЬ · MEDIUM",
		TitleFight: true,
		BeltNote:   "БОЙ ЗА ПОЯС · 2 ЗАЩИТЫ",
		A:          DuelFighter{Name: "Вова", Rating: 1064, Gain: 22, Loss: 10, HasBelt: true},
		B:          DuelFighter{Name: "Дима", Rating: 1018, Gain: 26, Loss: 6},
		WinsA:      7,
		WinsB:      6,
		Streak:     "последние 3 за Вова",
		Code:       "QWER",
	})
	if err != nil {
		t.Fatalf("RenderDuelCard: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != duelW || b.Dy() != duelH {
		t.Errorf("bounds = %dx%d, want %dx%d", b.Dx(), b.Dy(), duelW, duelH)
	}

	// Also test first-ever meeting (0:0, non-title, no ratings).
	plain, err := RenderDuelCard(DuelCard{
		A: DuelFighter{Name: "Али"},
		B: DuelFighter{Name: "Боб"},
	})
	if err != nil || len(plain) == 0 {
		t.Fatalf("plain RenderDuelCard failed: %v", err)
	}
}
