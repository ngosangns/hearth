---------------------------- MODULE AutoRestart ----------------------------
(* One service's `restart:` timer in go/internal/supervisor: a crash of a    *)
(* service that should run arms a delayed respawn, and start, stop and       *)
(* restart may all happen before it fires.                                   *)
(*   TOKEN  = a respawn fires only if no start or stop came since the crash  *)
(*   ALIVE  = a respawn fires only on a row still `failed`                    *)
(*   BUDGET = at most MaxRestarts respawns for crashes in a row              *)
EXTENDS Naturals
CONSTANTS TOKEN, ALIVE, BUDGET, MaxRestarts, MaxSteps

VARIABLES procs,    \* live processes of the service
          row,      \* "stopped" | "running" | "failed"
          desired,  \* "stopped" | "running"
          token,    \* replaced by every start and stop
          timers,   \* tokens the armed respawns were scheduled under
          crashed,  \* crashes in a row without reaching ready
          stale,    \* a respawn of an older run spawned
          steps
vars == <<procs, row, desired, token, timers, crashed, stale, steps>>

Init == /\ procs = 0 /\ row = "stopped" /\ desired = "stopped" /\ token = 0
        /\ timers = {} /\ crashed = 0 /\ stale = FALSE /\ steps = 0

Step == steps < MaxSteps /\ steps' = steps + 1

(* A start of a service that is up does nothing. *)
UserStart == /\ Step /\ row # "running"
             /\ procs' = procs + 1 /\ row' = "running" /\ desired' = "running"
             /\ token' = token + 1
             /\ UNCHANGED <<timers, crashed, stale>>

UserStop == /\ Step /\ procs' = 0 /\ row' = "stopped" /\ desired' = "stopped"
            /\ token' = token + 1
            /\ UNCHANGED <<timers, crashed, stale>>

Ready == /\ Step /\ row = "running" /\ crashed > 0 /\ crashed' = 0
         /\ UNCHANGED <<procs, row, desired, token, timers, stale>>

Crash == /\ Step /\ row = "running" /\ procs > 0
         /\ procs' = procs - 1 /\ row' = "failed" /\ crashed' = crashed + 1
         /\ IF ~BUDGET \/ crashed < MaxRestarts
              THEN timers' = timers \cup {token}
              ELSE UNCHANGED timers
         /\ UNCHANGED <<desired, token, stale>>

Fire(t) == /\ t \in timers /\ timers' = timers \ {t}
           /\ IF /\ desired = "running"
                 /\ ~ALIVE \/ row = "failed"
                 /\ ~TOKEN \/ t = token
                THEN /\ procs' = procs + 1 /\ row' = "running"
                     /\ token' = token + 1
                     /\ stale' = (stale \/ t # token)
                ELSE UNCHANGED <<procs, row, token, stale>>
           /\ UNCHANGED <<desired, crashed, steps>>

Next == UserStart \/ UserStop \/ Ready \/ Crash \/ (\E t \in timers : Fire(t))
Spec == Init /\ [][Next]_vars

OneProcess == procs <= 1
StoppedStays == desired = "stopped" => procs = 0
(* A timer armed by an earlier run must not cut a later run's delay short. *)
NoStaleRespawn == ~stale
(* The budget: without a ready in between, no more than MaxRestarts respawns *)
(* follow crashes. A manual start does not refill it.                        *)
WithinBudget == crashed > MaxRestarts => timers \subseteq 0..(token - 1)
=============================================================================
