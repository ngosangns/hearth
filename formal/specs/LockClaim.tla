----------------------------- MODULE LockClaim -----------------------------
(* go/internal/manager/lock.go: daemons claiming one runtime directory that  *)
(* holds the lock of a dead daemon. A claimer can be killed between creating *)
(* the lock directory and finishing it.                                      *)
(*   MUTEX   = a kernel flock around looking at the lock and acting on it    *)
(*   RECOVER = a half-written lock of a dead claimer is moved aside          *)
EXTENDS Naturals, FiniteSets
CONSTANTS Claimers, MUTEX, RECOVER, MaxDeaths

VARIABLES lock,    \* [who, complete] ; who = "none" means no directory
          pc,      \* per claimer
          dead,    \* set of daemons whose pid is gone
          holder   \* who holds the flock
vars == <<lock, pc, dead, holder>>

Empty == [who |-> "none", complete |-> FALSE]
Init == /\ lock = [who |-> "old", complete |-> TRUE]
        /\ pc = [c \in Claimers |-> "look"]
        /\ dead = {"old"} /\ holder = "none"

Take(c) == IF MUTEX THEN holder = "none" /\ holder' = c ELSE UNCHANGED holder
Drop    == IF MUTEX THEN holder' = "none" ELSE UNCHANGED holder

(* Read the directory and decide. With MUTEX the decision is acted on before *)
(* anyone else can look; without it they are separate steps.                 *)
Look(c) ==
  /\ pc[c] = "look" /\ Take(c)
  /\ pc' = [pc EXCEPT ![c] =
        IF lock.who = "none" THEN "create"
        ELSE IF lock.who \in dead /\ (lock.complete \/ RECOVER) THEN "remove"
        ELSE IF lock.who \in dead THEN "refused"
        ELSE "yield"]
  /\ UNCHANGED <<lock, dead>>

Yield(c) == /\ pc[c] = "yield" /\ Drop /\ UNCHANGED <<lock, dead>>
            /\ pc' = [pc EXCEPT ![c] = IF lock.complete /\ lock.who \notin dead THEN "lost" ELSE "look"]

Refused(c) == /\ pc[c] = "refused" /\ Drop /\ pc' = [pc EXCEPT ![c] = "error"]
              /\ UNCHANGED <<lock, dead>>

(* rename() of whatever is at the path now *)
Remove(c) == /\ pc[c] = "remove" /\ lock' = Empty /\ Drop
             /\ pc' = [pc EXCEPT ![c] = "look"] /\ UNCHANGED dead

Create(c) == /\ pc[c] = "create"
             /\ IF lock.who = "none"
                  THEN lock' = [who |-> c, complete |-> FALSE] /\ pc' = [pc EXCEPT ![c] = "finish"] /\ UNCHANGED holder
                  ELSE pc' = [pc EXCEPT ![c] = "look"] /\ Drop /\ UNCHANGED lock
             /\ UNCHANGED dead

Finish(c) == /\ pc[c] = "finish" /\ Drop
             /\ lock' = IF lock.who = c THEN [lock EXCEPT !.complete = TRUE] ELSE lock
             /\ pc' = [pc EXCEPT ![c] = "owner"] /\ UNCHANGED dead

(* The kernel drops a dead process's flock. *)
Die(c) == /\ pc[c] \notin {"dead", "lost", "error"} /\ Cardinality(dead) - 1 < MaxDeaths
          /\ dead' = dead \union {c} /\ pc' = [pc EXCEPT ![c] = "dead"]
          /\ holder' = (IF holder = c THEN "none" ELSE holder) /\ UNCHANGED lock

Step(c) == Look(c) \/ Yield(c) \/ Refused(c) \/ Remove(c) \/ Create(c) \/ Finish(c)
Next == \E c \in Claimers : Step(c) \/ Die(c)
Spec == Init /\ [][Next]_vars /\ \A c \in Claimers : SF_vars(Step(c))

Owners == {c \in Claimers : pc[c] = "owner"}
AtMostOneOwner == Cardinality(Owners) <= 1
NoneRefused == \A c \in Claimers : pc[c] # "error"
SomeoneOwns == (\E c \in Claimers : pc[c] = "look") ~> (Owners # {} \/ Cardinality(dead) > 1)
=============================================================================
