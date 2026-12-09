---- MODULE Root ----
I == INSTANCE M WITH c <- 1
foo == 2
R == [foo |-> I!Op]
====
