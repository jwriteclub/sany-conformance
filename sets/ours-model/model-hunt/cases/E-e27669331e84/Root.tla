---- MODULE Root ----
RECURSIVE F(_)
F(x) == LET I == INSTANCE M IN F(x)
====
