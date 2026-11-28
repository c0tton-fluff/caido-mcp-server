package tools_test

// Tool list budgets in bytes, see TestToolListBudget. Measured at v4.5.0:
// default 91,978, compact 62,029, core 39,393, core with compact 23,315.
//
// Raised at v4.6.0 for parameters on caido_get_request, caido_get_replay_entry
// and caido_list_requests: measured 95,362 / 64,028 / 42,777 / 25,314.
//
// Raised again for WebSocket replay entry reads (caido_get_replay_entry in
// replay/core) and draft tools (caido_set_ws_message_draft and
// caido_clear_ws_message_draft in websocket): measured
// 100,422 / 67,275 / 45,135 / 26,514. Budgets leave 2 to 4% headroom above
// measured; a change that needs more should shorten a description first.
const (
	budgetDefault     = 103000
	budgetCompact     = 69000
	budgetCore        = 46500
	budgetCoreCompact = 27500
)
