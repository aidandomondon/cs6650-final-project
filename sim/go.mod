module github.com/aidandomondon/cs6650-final-project/sim

go 1.27.1

require github.com/aidandomondon/cs6650-final-project/replica v0.0.0

require (
	github.com/aidandomondon/cs6650-final-project/crdt v0.0.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
)

replace (
	github.com/aidandomondon/cs6650-final-project/crdt => ../crdt
	github.com/aidandomondon/cs6650-final-project/replica => ../replica
)
