module github.com/aidandomondon/cs6650-final-project/exp

go 1.27.1

require (
	github.com/aidandomondon/cs6650-final-project/replica v0.0.0
	github.com/coder/websocket v1.8.15
)

require github.com/aidandomondon/cs6650-final-project/crdt v0.0.0 // indirect

replace (
	github.com/aidandomondon/cs6650-final-project/crdt => ../crdt
	github.com/aidandomondon/cs6650-final-project/replica => ../replica
)
