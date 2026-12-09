---- MODULE T ----
CONSTANT c
RECURSIVE F(_, _)
H == 1
G == F(H, 1)
F(Op(_), x) == Op(c)
====
