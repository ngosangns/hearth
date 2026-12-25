----------------------------- MODULE Leftovers -----------------------------
(* go/internal/supervisor/engine_flow.go reapLeftovers: a service whose      *)
(* leader exits on its own. The tree sampler is periodic, so a child can be  *)
(* forked and the leader gone before any sample holds it. Once the group is  *)
(* empty its number can be taken by an unrelated process.                    *)
(*   SEARCH = the group the leader led is searched after the exit            *)
(*   GUARD  = a process numbered like the group with another start time      *)
(*            means the group is not ours any more                           *)
EXTENDS Naturals
CONSTANTS SEARCH, GUARD

VARIABLES leader,   \* "alive" | "exited" | "reaped" (the exit has been handled)
          child,    \* "none" | "alive" | "dead"
          sampled,  \* the sampler has seen the child
          stranger  \* "none" | "alive" | "killed": took the number, leads a new group
vars == <<leader, child, sampled, stranger>>

Init == leader = "alive" /\ child = "none" /\ sampled = FALSE /\ stranger = "none"

Fork == /\ leader = "alive" /\ child = "none" /\ child' = "alive"
        /\ UNCHANGED <<leader, sampled, stranger>>
Sample == /\ leader = "alive" /\ child = "alive" /\ sampled' = TRUE
          /\ UNCHANGED <<leader, child, stranger>>
Exit == /\ leader = "alive" /\ leader' = "exited" /\ UNCHANGED <<child, sampled, stranger>>

(* The number is free only while the group has no member. *)
Reuse == /\ leader # "alive" /\ child # "alive" /\ stranger = "none"
         /\ stranger' = "alive" /\ UNCHANGED <<leader, child, sampled>>

Reap == /\ leader = "exited" /\ leader' = "reaped"
        /\ LET ours == stranger = "none" \/ ~GUARD IN
             /\ child' = (IF child = "alive" /\ (sampled \/ (SEARCH /\ ours)) THEN "dead" ELSE child)
             /\ stranger' = (IF stranger = "alive" /\ SEARCH /\ ours THEN "killed" ELSE stranger)
        /\ UNCHANGED sampled

Next == Fork \/ Sample \/ Exit \/ Reuse \/ Reap
Spec == Init /\ [][Next]_vars

NothingLeftRunning == leader = "reaped" => child # "alive"
StrangersUntouched == stranger # "killed"
=============================================================================
