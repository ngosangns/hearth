----------------------------- MODULE Lifecycle -----------------------------
(* One service across go/internal/supervisor and go/internal/manager: a      *)
(* queue of start/stop operations, a start that may never finish on its own  *)
(* (a readiness:exit job, a hung preparation), a catalog reload that removes *)
(* the service, and a daemon that can be killed at any step.                 *)
(*   INTERRUPT = accepting a stop ends the wait of the start in front of it  *)
(*   SETTLE    = a new daemon ends rows left in flight without a process     *)
(*   RETIRE    = a reload refuses new starts of what it is removing          *)
EXTENDS Naturals, Sequences
CONSTANTS INTERRUPT, SETTLE, RETIRE, MaxOps, MaxCrashes

VARIABLES row,       \* "stopped" | "preparing" | "running" | "failed"
          desired,   \* "stopped" | "running"
          proc,      \* a process of this service is alive
          tracked,   \* the row holds its identity
          queue,     \* accepted operations not yet finished
          busy,      \* the head of the queue is executing
          reload,    \* "none" | "stopping" | "swapped"
          ops, crashes
vars == <<row, desired, proc, tracked, queue, busy, reload, ops, crashes>>

Init == /\ row = "stopped" /\ desired = "stopped" /\ proc = FALSE /\ tracked = FALSE
        /\ queue = <<>> /\ busy = FALSE /\ reload = "none" /\ ops = 0 /\ crashes = 0

StopWaiting == \E i \in 1..Len(queue) : queue[i] = "stop"

(* The HTTP surface rejects an id the catalog does not have. *)
Accept(op) == /\ ops < MaxOps /\ reload # "swapped"
              /\ queue' = Append(queue, op) /\ ops' = ops + 1
              /\ UNCHANGED <<row, desired, proc, tracked, busy, reload, crashes>>

Pop == queue' = Tail(queue) /\ busy' = FALSE

BeginStart ==
  /\ ~busy /\ queue # <<>> /\ Head(queue) = "start"
  /\ IF \/ (INTERRUPT /\ StopWaiting)
        \/ (RETIRE /\ reload # "none")
        \/ reload = "swapped"
        \/ proc
       THEN Pop /\ UNCHANGED <<row, desired>>
       ELSE busy' = TRUE /\ row' = "preparing" /\ desired' = "running" /\ UNCHANGED queue
  /\ UNCHANGED <<proc, tracked, reload, ops, crashes>>

(* The start gets to spawn. It is allowed to never do so: no fairness. *)
Spawn == /\ busy /\ Head(queue) = "start" /\ row = "preparing"
         /\ ~(INTERRUPT /\ StopWaiting)
         /\ proc' = TRUE /\ tracked' = TRUE /\ row' = "running" /\ Pop
         /\ UNCHANGED <<desired, reload, ops, crashes>>

Interrupted == /\ INTERRUPT /\ busy /\ Head(queue) = "start" /\ StopWaiting
               /\ Pop /\ UNCHANGED <<row, desired, proc, tracked, reload, ops, crashes>>

RunStop == /\ ~busy /\ queue # <<>> /\ Head(queue) = "stop"
           /\ proc' = IF tracked THEN FALSE ELSE proc
           /\ tracked' = FALSE /\ row' = "stopped" /\ desired' = "stopped" /\ Pop
           /\ UNCHANGED <<reload, ops, crashes>>

(* Reload stops the service if it is active, then swaps the catalog. The     *)
(* stop and the swap are separate steps: other work runs between them.       *)
ReloadStop == /\ reload = "none" /\ ~busy
              /\ proc' = IF tracked THEN FALSE ELSE proc
              /\ tracked' = FALSE /\ row' = "stopped" /\ desired' = "stopped"
              /\ reload' = "stopping" /\ UNCHANGED <<queue, busy, ops, crashes>>

ReloadSwap == /\ reload = "stopping" /\ reload' = "swapped"
              /\ (RETIRE => ~busy)
              /\ UNCHANGED <<row, desired, proc, tracked, queue, busy, ops, crashes>>

(* SIGKILL. Operations and the reload die with the daemon; the row and any   *)
(* spawned process stay.                                                     *)
Crash == /\ crashes < MaxCrashes /\ reload = "none"
         /\ crashes' = crashes + 1 /\ queue' = <<>> /\ busy' = FALSE
         /\ IF SETTLE /\ row = "preparing"
              THEN row' = (IF desired = "running" THEN "failed" ELSE "stopped")
              ELSE UNCHANGED row
         /\ UNCHANGED <<desired, proc, tracked, reload, ops>>

Next == \/ Accept("start") \/ Accept("stop")
        \/ BeginStart \/ Spawn \/ Interrupted \/ RunStop
        \/ ReloadStop \/ ReloadSwap \/ Crash

Fair == /\ WF_vars(BeginStart) /\ WF_vars(RunStop) /\ WF_vars(Interrupted)

Spec == Init /\ [][Next]_vars /\ Fair

Quiet == queue = <<>> /\ ~busy
NothingInFlight == Quiet => row # "preparing"
StoppedMeansStopped == (Quiet /\ row = "stopped") => ~proc
NoUnreachableProcess == (reload = "swapped" /\ Quiet) => ~proc
StopCompletes == StopWaiting ~> ~StopWaiting
=============================================================================
