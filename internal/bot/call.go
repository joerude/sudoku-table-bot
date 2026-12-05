package bot

import (
	"errors"
	"log"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/joerude/sudoku-bot-telegram/internal/storage"
)

// callTTL is how long a call to play waits for every member's answer.
const callTTL = 30 * time.Minute

// Toasts of the call buttons.
const (
	callClosedToast    = "Сбор уже закрыт"
	callNotMemberToast = "Ты не в этом сборе"
	callBusyText       = "Сбор уже идёт, отвечай кнопкой под ним"
)

// startCall posts a call to play: every active player is mentioned and has to
// answer «Играю» before the room is made (startCalledGame). posted=false with a
// nil error means a guard already replied.
func (b *Bot) startCall(c tele.Context, difficulty, mode string) (posted bool, err error) {
	season, err := b.ensure(c)
	if err != nil {
		return false, b.fail(c, "startCall.ensure", err)
	}
	if season == nil {
		return false, nil
	}
	chatID := c.Chat().ID
	if !b.enoughPlayers(c, chatID) {
		return false, nil
	}
	pending, err := b.st.ActivePendingGame(chatID)
	if err != nil {
		return false, b.fail(c, "startCall.pending", err)
	}
	if pending != nil {
		return false, b.pendingConflict(c, pending, "inv:"+difficulty+":"+mode)
	}
	me := realSender(c)
	if me == nil {
		return false, nil
	}
	caller, err := b.st.PlayerByTg(chatID, me.ID)
	if err != nil {
		return false, b.fail(c, "startCall.caller", err)
	}
	if caller == nil {
		return false, b.ephemeral(c, guardJoinFirst)
	}
	now := time.Now()
	open, err := b.st.OpenCall(chatID)
	if err != nil {
		return false, b.fail(c, "startCall.open", err)
	}
	if open != nil {
		if !open.Expired(now) {
			return false, b.ephemeral(c, callBusyText)
		}
		b.expireCall(*open) // the ticker has not got to it yet
	}
	players, err := b.st.ListPlayers(chatID)
	if err != nil {
		return false, b.fail(c, "startCall.players", err)
	}
	ids := make([]int64, len(players))
	for i, p := range players {
		ids[i] = p.ID
	}
	expires := now.Add(callTTL)
	id, err := b.st.CreateCall(chatID, caller.ID, difficulty, mode, expires, ids)
	if errors.Is(err, storage.ErrCallOpen) {
		return false, b.ephemeral(c, callBusyText)
	}
	if err != nil {
		return false, b.fail(c, "startCall.create", err)
	}
	votes, err := b.st.CallVotes(id)
	if err != nil {
		return false, b.fail(c, "startCall.votes", err)
	}
	// A fresh message, never an edit: only a new message notifies the mentioned.
	text := callText(difficulty, votes, expires, loadLoc(b.chatTZ(chatID)))
	if stakes := b.preGameStakes(chatID, true); stakes != "" {
		text += "\n\n" + stakes
	}
	msg, err := b.tb.Send(c.Chat(), text, callKeyboard(id))
	if err != nil {
		_, _ = b.st.SetCallStatus(id, "open", "cancelled")
		return false, b.fail(c, "startCall.send", err)
	}
	if err := b.st.SetCallMsg(id, int64(msg.ID)); err != nil {
		log.Printf("startCall.msg: %v", err)
	}
	b.logEvent(storage.Event{ChatID: chatID, PlayerID: caller.ID, Kind: "call", Detail: "open"})
	return true, nil
}

// callTap loads the call of a pressed button and the presser. ok=false means
// the tap was already answered (closed call, unknown presser).
func (b *Bot) callTap(c tele.Context) (*storage.Call, *storage.Player, bool) {
	call, err := b.st.CallByID(parseID(c.Data()))
	if err != nil {
		_ = b.fail(c, "callTap.call", err)
		return nil, nil, false
	}
	if call == nil || call.Status != "open" {
		_ = c.Respond(&tele.CallbackResponse{Text: callClosedToast})
		return nil, nil, false
	}
	if call.Expired(time.Now()) {
		b.expireCall(*call)
		_ = c.Respond(&tele.CallbackResponse{Text: callClosedToast})
		return nil, nil, false
	}
	me := realSender(c)
	if me == nil {
		_ = c.Respond(&tele.CallbackResponse{Text: "Не вижу, кто ты"})
		return nil, nil, false
	}
	player, err := b.st.PlayerByTg(call.ChatID, me.ID)
	if err != nil {
		_ = b.fail(c, "callTap.player", err)
		return nil, nil, false
	}
	if player == nil {
		_ = c.Respond(&tele.CallbackResponse{Text: guardJoinFirst})
		return nil, nil, false
	}
	return call, player, true
}

// notMember answers a vote that did not land: the call closed in between, or
// the presser is not one of its members.
func (b *Bot) notMember(c tele.Context, callID int64) error {
	text := callNotMemberToast
	if call, err := b.st.CallByID(callID); err == nil && call != nil && call.Status != "open" {
		text = callClosedToast
	}
	return c.Respond(&tele.CallbackResponse{Text: text})
}

// onCallYes records «Играю»; the last member's yes makes the room.
func (b *Bot) onCallYes(c tele.Context) error {
	call, player, ok := b.callTap(c)
	if !ok {
		return nil
	}
	member, err := b.st.VoteCall(call.ID, player.ID, "yes")
	if err != nil {
		return b.fail(c, "onCallYes.vote", err)
	}
	if !member {
		return b.notMember(c, call.ID)
	}
	votes, err := b.st.CallVotes(call.ID)
	if err != nil {
		return b.fail(c, "onCallYes.votes", err)
	}
	// A repeated yes from a ready call retries the start too: the room may
	// have failed before (an open game in the chat, usdoku down).
	if storage.CallReady(votes) {
		return b.startCalledGame(c, call, votes)
	}
	_ = c.Respond(&tele.CallbackResponse{Text: "Ты в деле"})
	b.editCall(call, votes)
	return nil
}

// onCallNo closes the call: a member's no declines it, the caller's no
// cancels it.
func (b *Bot) onCallNo(c tele.Context) error {
	call, player, ok := b.callTap(c)
	if !ok {
		return nil
	}
	member, err := b.st.VoteCall(call.ID, player.ID, "no")
	if err != nil {
		return b.fail(c, "onCallNo.vote", err)
	}
	if !member {
		return b.notMember(c, call.ID)
	}
	status, toast, text := "declined", "Сбор закрыт", callDeclinedText(call.Difficulty, *player)
	if player.ID == call.CreatedBy {
		status, toast, text = "cancelled", "Сбор отменён", callCancelledText(call.Difficulty)
	}
	won, err := b.st.SetCallStatus(call.ID, "open", status)
	if err != nil {
		return b.fail(c, "onCallNo.status", err)
	}
	if !won {
		return c.Respond(&tele.CallbackResponse{Text: callClosedToast})
	}
	_ = c.Respond(&tele.CallbackResponse{Text: toast})
	if err := b.editPost(call.ChatID, call.MsgID, text, nil); err != nil {
		log.Printf("onCallNo.edit: %v", err)
	}
	b.logEvent(storage.Event{ChatID: call.ChatID, PlayerID: player.ID, Kind: "call", Detail: status})
	return nil
}

// startCalledGame makes the room of a call everybody said yes to. Only the tap
// that moves the call to started goes on, so two last taps make one room. When
// the room is not made (a guard replied), the call opens again and the next
// «Играю» retries.
func (b *Bot) startCalledGame(c tele.Context, call *storage.Call, votes []storage.CallVote) error {
	won, err := b.st.SetCallStatus(call.ID, "open", "started")
	if err != nil {
		return b.fail(c, "startCalledGame.claim", err)
	}
	if !won {
		return c.Respond(&tele.CallbackResponse{Text: "Ты в деле"})
	}
	if err := b.editPost(call.ChatID, call.MsgID, callStartingText(call.Difficulty, votes), nil); err != nil {
		log.Printf("startCalledGame.edit: %v", err)
	}
	var createdBy int64
	members := make([]storage.Player, len(votes))
	for i, v := range votes {
		members[i] = v.Player
		if v.Player.ID == call.CreatedBy && v.Player.TgID.Valid {
			createdBy = v.Player.TgID.Int64
		}
	}
	room, err := b.createGameRoomBy(c, call.Difficulty, call.Mode, "", placeNone, createdBy)
	if err != nil || room == nil {
		if _, serr := b.st.SetCallStatus(call.ID, "started", "open"); serr != nil {
			log.Printf("startCalledGame.reopen: %v", serr)
		}
		b.editCall(call, votes)
		if err != nil {
			return b.fail(c, "startCalledGame.room", err)
		}
		return nil // a guard already replied
	}
	if err := b.st.SetCallGame(call.ID, room.gameID); err != nil {
		log.Printf("startCalledGame.game: %v", err)
	}
	text := b.gameCardText(call.ChatID, call.Difficulty, call.Mode, room.code) + "\n\n" + mentions(members)
	if err := b.publishCard(room, call.ChatID, "", text, recordKeyboard(room.gameID)); err != nil {
		log.Printf("startCalledGame.card: %v", err)
	}
	if err := b.editPost(call.ChatID, call.MsgID, callStartedText(call.Difficulty, votes), nil); err != nil {
		log.Printf("startCalledGame.edit: %v", err)
	}
	b.logEvent(storage.Event{ChatID: call.ChatID, GameID: room.gameID, PlayerID: call.CreatedBy,
		Kind: "call", Detail: "started"})
	return nil
}

// editCall redraws an open call with its buttons.
func (b *Bot) editCall(call *storage.Call, votes []storage.CallVote) {
	text := callText(call.Difficulty, votes, call.ExpiresAt, loadLoc(b.chatTZ(call.ChatID)))
	if stakes := b.preGameStakes(call.ChatID, false); stakes != "" {
		text += "\n\n" + stakes
	}
	if err := b.editPost(call.ChatID, call.MsgID, text, callKeyboard(call.ID)); err != nil {
		log.Printf("editCall: %v", err)
	}
}

// expireCall closes an open call whose time is over (a tap or a new call got
// there before the ticker).
func (b *Bot) expireCall(call storage.Call) {
	won, err := b.st.SetCallStatus(call.ID, "open", "expired")
	if err != nil {
		log.Printf("expireCall: %v", err)
		return
	}
	if won {
		b.showExpiredCall(call)
	}
}

// expireCalls is the ticker step that closes calls nobody finished in time.
func (b *Bot) expireCalls() {
	calls, err := b.st.ExpireCalls(time.Now())
	if err != nil {
		log.Printf("expireCalls: %v", err)
	}
	for _, call := range calls {
		b.showExpiredCall(call)
	}
}

// showExpiredCall turns the call message into «не собрался» with who it waited
// for and a button to call again.
func (b *Bot) showExpiredCall(call storage.Call) {
	b.logEvent(storage.Event{ChatID: call.ChatID, PlayerID: call.CreatedBy, Kind: "call", Detail: "expired"})
	if call.MsgID == 0 {
		return
	}
	votes, err := b.st.CallVotes(call.ID)
	if err != nil {
		log.Printf("showExpiredCall.votes: %v", err)
		return
	}
	text := callExpiredText(call.Difficulty, storage.CallWaiting(votes))
	if err := b.editPost(call.ChatID, call.MsgID, text, callAgainKeyboard(call.Difficulty, call.Mode)); err != nil {
		log.Printf("showExpiredCall.edit: %v", err)
	}
}

// onCallAgain starts a new call from an expired one; the old message loses
// its button once the new call is out.
func (b *Bot) onCallAgain(c tele.Context) error {
	difficulty, mode := parseNewGameArgs(strings.Split(c.Data(), ":"))
	posted, err := b.startCall(c, difficulty, mode)
	if posted && c.Callback() != nil && c.Callback().Message != nil {
		if _, eerr := b.tb.EditReplyMarkup(c.Callback().Message, nil); eerr != nil {
			log.Printf("onCallAgain.markup: %v", eerr)
		}
	}
	_ = c.Respond()
	return err
}
