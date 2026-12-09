---- MODULE Root ----
Op(x) == LET I == INSTANCE M IN x
THEOREM TRUE BY Op(1)!:!I
====
