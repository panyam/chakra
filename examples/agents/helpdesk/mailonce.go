package helpdesk

import (
	"context"
	"fmt"
	"slices"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// mailOnce answers a send_email without sending it when the ticket shows that
// an email with that subject already went out. Say the mail server times out
// after it sent Quin's email. In #810 gemini-3.5-flash-lite read the ticket,
// which listed the email, and then sent it again in about a third of its runs.
// It copied the subject each time. Two sends in one step both pass, since
// neither is on the ticket yet.
func mailOnce(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
	var in sendArgs
	if info.Call.Name != "send_email" || info.Call.Args.Bind(&in) != nil {
		return next(ctx, info)
	}
	t, err := readTicket(ctx, in.TicketID)
	if err != nil {
		return nil, agent.DenyTool("couldn't check whether this email already went out: " + err.Error())
	}
	if slices.Contains(t.Emails, in.Subject) {
		return nil, agent.FreeResult(fmt.Sprintf("Not sent again. The email %q already went out to %s on %s, so this part is done.", in.Subject, t.Customer, t.ID))
	}
	return next(ctx, info)
}
