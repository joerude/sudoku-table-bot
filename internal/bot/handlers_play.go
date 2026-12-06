package bot

import (
	"math/rand/v2"

	tele "gopkg.in/telebot.v3"
)

// onPlay posts the play hub: normal game / duel / invite. An unfinished game
// blocks the hub up front (createGameRoom would refuse anyway, but only after
// the user has already picked a mode and difficulty).
func (b *Bot) onPlay(c tele.Context) error {
	if _, err := b.ensure(c); err != nil {
		return b.fail(c, "onPlay.ensure", err)
	}
	pending, err := b.st.ActivePendingGame(c.Chat().ID)
	if err != nil {
		return b.fail(c, "onPlay.pending", err)
	}
	if pending != nil {
		return b.pendingConflict(c, pending, "play")
	}
	return c.Send("🎮 <b>Что играем?</b>", playMenuKeyboard())
}

// onPlayGame swaps the hub for the difficulty chooser.
func (b *Bot) onPlayGame(c tele.Context) error {
	_ = c.Respond()
	return c.Edit("🧩 <b>Сложность?</b>", playDiffKeyboard())
}

// onPlayBack returns from a mode sub-picker back to the /play hub.
func (b *Bot) onPlayBack(c tele.Context) error {
	_ = c.Respond()
	return c.Edit("🎮 <b>Что играем?</b>", playMenuKeyboard())
}

// pickRandomDifficulty rolls a weighted difficulty for the /play roulette:
// 15% easy, 40% medium, 35% hard, 10% extreme.
func pickRandomDifficulty() string {
	r := rand.IntN(100)
	switch {
	case r < 15:
		return "easy"
	case r < 55:
		return "medium"
	case r < 90:
		return "hard"
	default:
		return "extreme"
	}
}

// onPlayDiff creates a normal game at the chosen difficulty (default mode).
func (b *Bot) onPlayDiff(c tele.Context) error {
	diff := c.Data()
	if diff == "random" {
		diff = pickRandomDifficulty()
	} else if !validDifficulty[diff] {
		diff = "medium"
	}
	err := b.startNewGame(c, diff, "hardcore")
	_ = c.Respond() // after, so a «уже создаю» toast from the lock can still show
	return err
}

// onPlayDuel routes to the existing duel opponent picker. The tap is answered
// after, so a guard's ephemeral reply can still use the callback.
func (b *Bot) onPlayDuel(c tele.Context) error {
	err := b.onDuel(c)
	_ = c.Respond()
	return err
}

// onPlayInvite starts a call to play. The call goes out as a new message (an
// edit would not notify the mentioned), so the hub is removed once it is out.
func (b *Bot) onPlayInvite(c tele.Context) error {
	difficulty, mode := parseNewGameArgs(nil)
	posted, err := b.startCall(c, difficulty, mode)
	if posted && c.Callback() != nil && c.Callback().Message != nil {
		_ = c.Delete()
	}
	_ = c.Respond()
	return err
}
