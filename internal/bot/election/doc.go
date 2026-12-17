// Package election is the bot response election and request guard: the
// Redis-backed coordination that lets several bots observing the same
// command delivery execute it once and answer the user exactly once, plus
// the per-event dedup lock and per-user rate limit used when the election is
// disabled and by routes outside the command registry.
//
// The Redis keys, Lua scripts, TTLs and the msgpack encoding of Result are a
// contract shared with the previous Cloud generation during the AuthV3
// dual-run; ContractParts exposes them for the fingerprint test in the bot
// transport package.
package election
