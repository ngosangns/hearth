--------------------------- MODULE SharedCatalog ---------------------------
(* go/internal/manager/shared_http.go: smp's catalog is derived from the     *)
(* instance registry. Concurrent attaches and removes each change the        *)
(* registry and then rebuild the catalog; a swap stops running services the  *)
(* new catalog does not have.                                                *)
(*   ATOMIC = the registry is read and the catalog swapped under one lock    *)
EXTENDS FiniteSets
CONSTANTS Instances, ATOMIC

VARIABLES registry, catalog, running,
          pc,        \* per instance: "new" | "read" | "swap" | "done" | "leaving" | "gone"
          seen,      \* the registry each rebuild read
          wrong      \* instances a swap stopped while they were registered
vars == <<registry, catalog, running, pc, seen, wrong>>

Init == /\ registry = {} /\ catalog = {} /\ running = {} /\ wrong = {}
        /\ pc = [i \in Instances |-> "new"] /\ seen = [i \in Instances |-> {}]

Register(i) == /\ pc[i] = "new" /\ registry' = registry \union {i}
               /\ pc' = [pc EXCEPT ![i] = "read"]
               /\ UNCHANGED <<catalog, running, seen, wrong>>

Remove(i) == /\ pc[i] = "done" /\ registry' = registry \ {i}
             /\ running' = running \ {i}
             /\ pc' = [pc EXCEPT ![i] = "leaving"]
             /\ UNCHANGED <<catalog, seen, wrong>>

After(i) == IF i \in registry THEN "done" ELSE "gone"

Swap(next) == /\ catalog' = next /\ running' = running \cap next
              /\ wrong' = wrong \union ((running \ next) \cap registry)

(* Read and swap: one step under the lock, two without it. *)
Rebuild(i) == /\ ATOMIC /\ pc[i] \in {"read", "leaving"}
              /\ Swap(registry) /\ pc' = [pc EXCEPT ![i] = After(i)]
              /\ UNCHANGED <<registry, seen>>
Read(i) == /\ ~ATOMIC /\ pc[i] \in {"read", "leaving"}
           /\ seen' = [seen EXCEPT ![i] = registry] /\ pc' = [pc EXCEPT ![i] = "swap"]
           /\ UNCHANGED <<registry, catalog, running, wrong>>
Write(i) == /\ pc[i] = "swap" /\ Swap(seen[i]) /\ pc' = [pc EXCEPT ![i] = After(i)]
            /\ UNCHANGED <<registry, seen>>

Start(i) == /\ pc[i] = "done" /\ i \in catalog /\ running' = running \union {i}
            /\ UNCHANGED <<registry, catalog, pc, seen, wrong>>

Next == \E i \in Instances : Register(i) \/ Remove(i) \/ Rebuild(i) \/ Read(i) \/ Write(i) \/ Start(i)
Spec == Init /\ [][Next]_vars

Quiet == \A i \in Instances : pc[i] \in {"new", "done", "gone"}
CatalogIsRegistry == Quiet => catalog = registry
RegisteredNeverStopped == wrong = {}
=============================================================================
