--------------------------- MODULE MCOperations ---------------------------
EXTENDS Naturals
Clients == {1, 2, 3, 4}
Requests == {"a", "b", "c"}
RequestOf(c) == CASE c = 1 -> "a" [] c = 2 -> "a" [] c = 3 -> "b" [] c = 4 -> "c"
VARIABLES pc, accepted, started, ran, running
CONSTANTS ATOMIC, FIFO
INSTANCE Operations
=============================================================================
