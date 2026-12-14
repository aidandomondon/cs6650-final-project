1. What are the different purposes of the Replica ID, Sequence ID, Lamport timestamp, and version vector?
    - the doc says that the Lamport timestamp is separate from the sequence number
2. If the CRDT core is receiving individual ops from the op log, how does it know when to increment an element of its version vector?