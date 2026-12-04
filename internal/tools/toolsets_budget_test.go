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
// 100,422 / 67,275 / 45,135 / 26,514.
//
// Raised for Caido 0.60.0 native OOB toolset (caido_oob_session,
// caido_oob_list, caido_oob_wait, caido_oob_clear in oob) and
// caido_wait_for_request in history/core: measured
// 109,658 / 71,417 / 48,857 / 27,594.
//
// Raised for Caido 0.60.0 Power Pack (caido_highlight in history/core,
// caido_compress_project and caido_list_client_certificates in admin, plus
// env_var/compressed parameters): measured 114,278 / 73,885 / 50,124 /
// 28,465. Budgets leave 2 to 4% headroom above measured; a change that
// needs more should shorten a description first.
const (
	budgetDefault     = 117500
	budgetCompact     = 76000
	budgetCore        = 51600
	budgetCoreCompact = 29300
)
