---- MODULE Root ----
Op(x) == LET RECURSIVE R(_)
             R(a, b) == a
         IN x
G(P(_,_)) == 0
H == G(Op!:!R)
====
