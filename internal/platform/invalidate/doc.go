// Package invalidate defines the cache-invalidation port and an in-process
// implementation.
//
// Messages carry only a topic and a key, never payloads. Delivery is
// best-effort, so every subscriber must keep a TTL ceiling that heals a lost
// message.
//
// Every declared topic has a publisher and a subscriber. Authentication and
// credential checks read the database on every request, so no topic exists for
// them; a cache of that state must add its topic together with its publishers.
package invalidate
