package bot

import (
	tele "gopkg.in/telebot.v3"
)

// onInvite calls everyone to play (call.go): the room is made once all said yes.
func (b *Bot) onInvite(c tele.Context) error {
	difficulty, mode := parseNewGameArgs(c.Args())
	return b.startInvite(c, difficulty, mode)
}

// startInvite runs the call for an explicit difficulty/mode, so both /invite
// and the pending-conflict continuation can use it.
func (b *Bot) startInvite(c tele.Context, difficulty, mode string) error {
	_, err := b.startCall(c, difficulty, mode)
	return err
}

// onJoinIn toggles the presser's RSVP and refreshes the roster in place. Only
// invite cards posted before calls to play still carry this button.
func (b *Bot) onJoinIn(c tele.Context) error {
	gameID := parseID(c.Data())
	game, err := b.st.GameByID(gameID)
	if err != nil {
		return b.fail(c, "onJoinIn.game", err)
	}
	if game == nil || game.Status != "pending" {
		return c.Respond(&tele.CallbackResponse{Text: "Игра уже закрыта"})
	}
	me := realSender(c)
	if me == nil {
		return c.Respond(&tele.CallbackResponse{Text: "Не вижу кто ты"})
	}
	player, err := b.st.PlayerByTg(c.Chat().ID, me.ID)
	if err != nil {
		return b.fail(c, "onJoinIn.player", err)
	}
	if player == nil {
		return c.Respond(&tele.CallbackResponse{Text: guardJoinFirst})
	}
	nowIn, err := b.st.ToggleRsvp(gameID, player.ID)
	if err != nil {
		return b.fail(c, "onJoinIn.toggle", err)
	}
	roster, err := b.st.RsvpPlayers(gameID)
	if err != nil {
		return b.fail(c, "onJoinIn.roster", err)
	}
	players, err := b.st.ListPlayers(game.ChatID)
	if err != nil {
		return b.fail(c, "onJoinIn.players", err)
	}
	resp := "Ты в деле"
	if !nowIn {
		resp = "Ты не в деле"
	}
	_ = c.Respond(&tele.CallbackResponse{Text: resp})
	text := inviteText(game.Difficulty.String, game.UsdokuCode.String, players, roster)
	if b.setCardBase(gameID, text) {
		return nil // the card keeps its live lines under the refreshed roster
	}
	return c.Edit(text, inviteKeyboard(gameID, len(roster)))
}
