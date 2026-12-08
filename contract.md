Components:
- UI
- CRDT core
- Sync client
- Relay server
- Simulator

User                                                          Centralized
+------+  A    +------------+   B    +-------------+   C     +--------------+
| UI   | <---> | CRDT core  | <----> | Sync client | <-----> | Relay server |
+------+       +------------+        +-------------+         +--------------+

Contract B:
- Sync client sends:
  - Operations missed by user's replica along with each op's timestamp

Contract C:
- Sync client sends:
  - Request to reconnect
  - Version vector
  - New operations from this user [solved]
- Relay server sends:
  - Operations missing

On reconnect:
- Sync client sends user's version vector
- Relay server replies with missing operations
- Sync client relays that list of missing ops to CRDT core
- UI draws board