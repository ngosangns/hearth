---------------------------- MODULE Operations ----------------------------
(* go/internal/manager/operations.go: clients submit operations on one       *)
(* service, some of them retries of the same requestId.                      *)
(*   ATOMIC = the requestId check and the insert happen under one lock       *)
(*   FIFO   = a worker waits for the operation accepted before it, instead   *)
(*            of racing for a mutex                                          *)
EXTENDS Naturals, Sequences, FiniteSets
CONSTANTS Clients, Requests, RequestOf(_), ATOMIC, FIFO

VARIABLES pc, accepted, started, ran, running
vars == <<pc, accepted, started, ran, running>>

Known(r) == \E i \in 1..Len(accepted) : accepted[i] = r

Init == /\ pc = [c \in Clients |-> "new"]
        /\ accepted = <<>>          \* requestIds in acceptance order
        /\ started = {}             \* indexes into accepted that have run
        /\ ran = <<>>               \* indexes in execution order
        /\ running = 0

(* One step when ATOMIC; otherwise the lookup and the insert are two. *)
Submit(c) ==
  /\ pc[c] = "new"
  /\ IF Known(RequestOf(c))
       THEN pc' = [pc EXCEPT ![c] = "done"] /\ UNCHANGED accepted
       ELSE IF ATOMIC
              THEN pc' = [pc EXCEPT ![c] = "done"] /\ accepted' = Append(accepted, RequestOf(c))
              ELSE pc' = [pc EXCEPT ![c] = "insert"] /\ UNCHANGED accepted
  /\ UNCHANGED <<started, ran, running>>

Insert(c) == /\ pc[c] = "insert"
             /\ accepted' = Append(accepted, RequestOf(c))
             /\ pc' = [pc EXCEPT ![c] = "done"]
             /\ UNCHANGED <<started, ran, running>>

Run(i) == /\ running = 0 /\ i \in 1..Len(accepted) /\ i \notin started
          /\ FIFO => \A j \in 1..(i - 1) : j \in started
          /\ running' = i /\ started' = started \union {i} /\ ran' = Append(ran, i)
          /\ UNCHANGED <<pc, accepted>>

Finish == running # 0 /\ running' = 0 /\ UNCHANGED <<pc, accepted, started, ran>>

Done == /\ \A c \in Clients : pc[c] = "done"
        /\ Cardinality(started) = Len(accepted) /\ running = 0
        /\ UNCHANGED vars

Next == \/ \E c \in Clients : Submit(c) \/ Insert(c)
        \/ \E i \in 1..Cardinality(Clients) : Run(i)
        \/ Finish \/ Done

Spec == Init /\ [][Next]_vars

OncePerRequest == \A i, j \in 1..Len(accepted) : accepted[i] = accepted[j] => i = j
InAcceptanceOrder == \A i, j \in 1..Len(ran) : i < j => ran[i] < ran[j]
=============================================================================
