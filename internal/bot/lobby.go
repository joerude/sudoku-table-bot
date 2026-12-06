package bot

import (
	"log"
	"slices"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// featLobby adds who the room still waits for under «👀 В комнате» while the
// round has not started, and pings the chat once everyone expected has joined.
const featLobby = "lobby"

// evLobbyReady records that the "everyone is in the room" ping went out for a
// game, so a bot restart during a full lobby will not ping a second time.
const evLobbyReady = "lobby_ready"

// lobbyAllJoined reports whether every expected player (at least two) is
// currently in the room.
func lobbyAllJoined(joined, expected []string) bool {
	if len(joined) == 0 || len(expected) < 2 {
		return false
	}
	for _, name := range expected {
		if !slices.Contains(joined, name) {
			return false
		}
	}
	return true
}

// lobbyWaitLine is the line under «👀 В комнате»: who of the expected players
// is not in the room yet, or that everyone is. "" when nobody joined yet (the
// card shows nothing then) or there is no one to expect.
func lobbyWaitLine(joined, expected []string) string {
	if len(joined) == 0 || len(expected) < 2 {
		return ""
	}
	var missing []string
	for _, name := range expected {
		if !slices.Contains(joined, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return "✅ Все в комнате, можно стартовать"
	}
	return "⏳ Ждём: " + escJoin(missing)
}

// lobbyReadyText is the chat notification sent once everyone expected is in
// the room and the round can be started.
func lobbyReadyText(expected []storage.Player, code string) string {
	who := make([]string, len(expected))
	for i, p := range expected {
		who[i] = mention(p)
	}
	text := "🔔 <b>Все в комнате, можно стартовать</b>\n" + strings.Join(who, ", ")
	if code != "" {
		text += " · https://www.usdoku.com/" + esc(code)
	}
	return text
}

// notifyLobbyReady pings the chat once that every expected player has joined
// the room. Returns true if the ping was sent or already recorded earlier;
// returns false only on a transient send error so the caller can retry.
func (b *Bot) notifyLobbyReady(game *storage.Game, postMsgID int64, expected []storage.Player) bool {
	if b.tb == nil || len(expected) < 2 {
		return true
	}
	if evs, err := b.st.GameEvents(game.ChatID, game.ID, evLobbyReady); err == nil && len(evs) > 0 {
		return true
	}
	opts := &tele.SendOptions{
		ParseMode:             tele.ModeHTML,
		DisableWebPagePreview: true,
		AllowWithoutReply:     true,
	}
	if postMsgID != 0 {
		opts.ReplyTo = &tele.Message{ID: int(postMsgID)}
	}
	text := lobbyReadyText(expected, game.UsdokuCode.String)
	if _, err := b.tb.Send(tele.ChatID(game.ChatID), text, opts); err != nil {
		log.Printf("notifyLobbyReady %d: %v", game.ID, err)
		return false
	}
	b.logEvent(storage.Event{ChatID: game.ChatID, GameID: game.ID, Kind: evLobbyReady})
	return true
}

// lobbyExpected names who the room waits for: the two duelists in a duel, the
// «Я в деле» roster of an invite once anyone pressed it, otherwise every
// active player of the chat.
func (b *Bot) lobbyExpected(game *storage.Game) []string {
	return playerNames(b.lobbyExpectedPlayers(game))
}

// lobbyExpectedPlayers is lobbyExpected returning full Player records (needed
// to render Telegram mentions in the room-ready notification).
func (b *Bot) lobbyExpectedPlayers(game *storage.Game) []storage.Player {
	var players []storage.Player
	var err error
	targetID, isDuel, derr := b.st.DuelTargetID(game.ID)
	switch {
	case derr != nil:
		err = derr
	case isDuel:
		players, err = b.duelists(game, targetID)
	default:
		if game.PostKind.String == cardKindInvite {
			players, err = b.st.RsvpPlayers(game.ID)
		}
		if err == nil && len(players) == 0 {
			players, err = b.st.ListPlayers(game.ChatID)
		}
	}
	if err != nil {
		log.Printf("lobbyExpected %d: %v", game.ID, err) // no line beats a wrong one
		return nil
	}
	return players
}

func playerNames(players []storage.Player) []string {
	names := make([]string, len(players))
	for i, p := range players {
		names[i] = p.Name
	}
	return names
}

// duelists are the challenger (the game's creator) and the target.
func (b *Bot) duelists(game *storage.Game, targetID int64) ([]storage.Player, error) {
	var out []storage.Player
	if game.CreatedBy.Valid {
		p, err := b.st.PlayerByTg(game.ChatID, game.CreatedBy.Int64)
		if err != nil {
			return nil, err
		}
		if p != nil {
			out = append(out, *p)
		}
	}
	t, err := b.st.PlayerByID(targetID)
	if err != nil {
		return nil, err
	}
	if t != nil {
		out = append(out, *t)
	}
	return out, nil
}
