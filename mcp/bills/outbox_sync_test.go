package main

// Deliver outbox events before the call returns, so tests can assert on them.
func init() { outboxSync = true }
