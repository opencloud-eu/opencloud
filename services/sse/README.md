# SSE

The `sse` service is responsible for sending sse (Server-Sent Events) to a user. See [What is Server-Sent Events](https://medium.com/yemeksepeti-teknoloji/what-is-server-sent-events-sse-and-how-to-implement-it-904938bffd73) for a simple introduction and examples of server sent events.

## The Log Service Ecosystem

Log services like the `userlog`, `clientlog` and `sse` are responsible for composing notifications for a certain audience.
  -   The `userlog` service translates and adjusts messages to be human readable.
  -   The `clientlog` service composes machine readable messages, so clients can act without the need to query the server.
  -   The `sse` service is only responsible for sending these messages. It does not care about their form or language.

## Subscribing

Clients can subscribe to the `/sse` endpoint to be informed by the server when an event happens. The `sse` endpoint will respect language changes of the user without needing to reconnect. Note that SSE has a limitation of six open connections per browser which can be reached if one has opened various tabs of the Web UI pointing to the same OpenCloud instance.

## Keep SSE Connections Alive

Some intermediate proxies drop connections after an idle time with no activity. If this is the case, configure the `SSE_KEEPALIVE_INTERVAL` envvar. This will send periodic SSE comments to keep connections open.

## Sending Events

Other services send events through the event bus:

  -   `events.SendSSE` is sent to the listed users, on all their open connections.
  -   `events.BroadcastSSE` is sent to every user with an open connection. The `web` service uses it to tell the web clients about configuration changes, see the `web` service. A broadcast doesn't wait for a connection whose buffer is full, e.g. because its client stopped reading: that connection misses the event, all others get it. Broadcasts are handled one after the other, in the order of the event bus, so that e.g. two quick changes of the announcement can't arrive swapped.

Every replica of the `sse` service consumes all events with its own consumer group and sends them to the connections it holds. So it doesn't matter which replica the proxy connects a client to.

## Number of Open Connections

Every replica answers NATS requests on the subject `opencloud.sse.connections` with its number of open connections, e.g. `{"connections": 1234}`. The asking service sends one request and adds up the answers of all replicas that arrive within a short time. The `web` service uses it to spread the reloads of the web clients over a time that fits the number of clients. The `sse` service uses the connection of the event bus (`SSE_EVENTS_*`) for it. If it can't subscribe, it logs a warning and the asking services fall back to their defaults.

