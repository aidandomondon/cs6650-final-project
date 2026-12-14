# Running the whiteboard demo

Two browser whiteboards (Alice and Bob) sync through the relay. Alice goes offline, keeps drawing, and catches up when she reconnects. When both boards show the same hash, the replicas have converged.

Run each block in its own terminal tab (PowerShell on Windows, Terminal on macOS or Linux), starting from the repository root. You need Go installed. Start the relay first.

## 1. Relay (tab 1)

```sh
cd sync
go run ./cmd/relay -addr :18082
```

The relay keeps strokes in memory by default, so restarting it clears the board.

## 2. Alice (tab 2, UI on port 9001)

```sh
cd replica
go run ./cmd/replica -id alice -dir uitest -relay ws://localhost:18082/ws -ui 127.0.0.1:9001
```

## 3. Bob (tab 3, UI on port 9002)

```sh
cd replica
go run ./cmd/replica -id bob -dir uitest -relay ws://localhost:18082/ws -ui 127.0.0.1:9002
```

Alice and Bob have different IDs, so they can share the `uitest` folder: each gets its own `<id>.log`.

## 4. Steps in the browser

Open http://127.0.0.1:9001 (Alice) and http://127.0.0.1:9002 (Bob) side by side.

1. Both start offline. Click **Go online** on both.
2. Draw a stroke on Alice. It should appear on Bob within about half a second, and Strokes goes up on both.
3. On Alice, click **Go offline** and draw two shapes (for example a rectangle and an ellipse).
   - Alice shows "Not yet acknowledged: 2".
   - Bob does not see them.
4. On Bob, draw a line while Alice is offline.
5. On Alice, click **Go online**.
   - Pending drops to 0.
   - Both boards show every stroke.
   - **The short hash is identical on both.** This is the pass condition.
6. Press **Esc** in the middle of a drag. The stroke is discarded and nothing is saved.

## 5. Clean up

Press Ctrl+C in all three tabs first. Windows will not delete a log while a replica still has it open. Then, from the repository root:

```powershell
Remove-Item -Recurse -Force replica\uitest   # Windows
```
```sh
rm -rf replica/uitest                         # macOS / Linux
```

## Scripted demo (one command, no browser)

Starts the real relay, runs Alice and Bob, takes Alice offline, reconnects, restarts her from her log, and checks that the boards match at each step. It prints PASS or FAIL for each check and exits 0 only if everything passes.

```sh
cd replica
go run ./cmd/demo
```

It builds and starts the relay from `../sync` in this repository. To use a relay you already started (step 1), run `go run ./cmd/demo -relay-url ws://localhost:18082/ws` instead. All options:

| Flag | Meaning |
|---|---|
| `-relay-dir <path>` | Folder of the relay module (has `cmd/relay`, default `../sync`) |
| `-port N` | Port for the relay the demo starts (default 18083) |
| `-relay-url ws://localhost:18082/ws` | Use a relay that is already running instead of starting one |
| `-online N` | Strokes each replica draws while both are online (default 20) |
| `-offline N` | Strokes each replica draws while Alice is offline (default 50) |

It also prints timings: how long a stroke takes to appear on the other replica, and how long catch-up takes after reconnect.

## Your own private board

Leave out `-relay`. The Go online button stays greyed out and the board is saved only in your data folder.

```sh
cd replica
go run ./cmd/replica -id me -dir data -ui 127.0.0.1:9001
```

To keep a board that still syncs but is separate from others, run a relay on a different port and point only your replicas at it. A different ID or folder on the *same* relay still merges, because one relay is one shared board.

## Troubleshooting

| Problem | Cause and fix |
|---|---|
| `replica log is already in use by another process` | Another replica already has that log open. Use a different `-id` or `-dir`, or stop the other one. Never run two replicas with the same ID and folder. |
| `corrupt log … move the file aside` | The log was damaged. Rename it (`.bak`) and restart. The replica rebuilds from the relay. |
| Go online button is greyed out | The replica was started without `-relay`. |
| `go.mod file not found` | You are not in the `replica` folder. `cd` into it first. |
| Windows Defender flags a built `replica.exe` | False positive on an unsigned Go binary. Use `go run` instead. |
| `Remove-Item` fails with "being used by another process" | A replica is still running. Stop it with Ctrl+C, then delete. |

## Command-line mode (no browser)

Without `-ui`, the replica has a text prompt. It starts offline, so type `reconnect` to go online.

| Command | What it does |
|---|---|
| `draw x,y x,y …` | Draw pixels |
| `line x0 y0 x1 y1` | Draw a line |
| `status` | Ops, pixels, pending, acked, version vector, hash |
| `hash` | Print the board hash |
| `pending` | List ops the relay has not acknowledged |
| `reconnect` / `disconnect` | Go online / offline |
| `wait` | Wait until the relay has acknowledged everything |
| `export <file>` / `import <file>` | Save or load ops as a file |
| `quit` | Exit |
