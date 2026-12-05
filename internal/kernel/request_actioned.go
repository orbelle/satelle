package kernel

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bobmcallan/satelle/internal/item"
)

func (k *Kernel) ActionRequest(id, answer, session, actor string) (item.Request, error) {
	if strings.TrimSpace(answer) == "" {
		return item.Request{}, errors.New("--answer is required: the request.answered event id acted on (answered_event on the request's row)")
	}
	if session == "" {
		return item.Request{}, errors.New("satelle request actioned is an agent's verb: name the session (--session <session>)")
	}
	if strings.TrimSpace(k.Identity) == "" {
		return item.Request{}, errors.New("marking a request actioned needs a satelle login: run satelle login")
	}
	return k.requestAppend(id, item.KindRequestActioned, actor, func(r item.Request) (any, error) {
		switch r.Status {
		case item.RequestStatusOpen:
			return nil, fmt.Errorf("request %s is open: it has no answer to action", id)
		case item.RequestStatusWithdrawn:
			return nil, fmt.Errorf("request %s was withdrawn at %s; it has no answer to action", id, stamp(r.WithdrawnAt))
		case item.RequestStatusActioned:
			return nil, fmt.Errorf("request %s was already actioned at %s by %s (event %s)", id, stamp(r.ActionedAt), orDash(r.ActionedBy), r.ActionedEvent)
		}
		answered, err := k.Cache.Events(r.Item, item.KindRequestAnswered)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(item.RequestAnswerEvents(r, answered), answer) {
			return nil, fmt.Errorf("event %s is not an answer of request %s", answer, id)
		}
		if answer != r.AnsweredEvent {
			return nil, fmt.Errorf("answer %s of request %s is not its latest: %s at %s answered %s; act on the latest answer",
				answer, id, r.AnsweredEvent, stamp(r.AnsweredAt), answerText(r.AnswerOption, r.AnswerBody))
		}
		return item.RequestActioned{Request: id, Answer: answer, Session: session}, nil
	})
}
