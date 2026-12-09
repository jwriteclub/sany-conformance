(* Copyright 2026 Christopher O'Connell *)
(* SPDX-License-Identifier: Apache-2.0 *)
---- MODULE Root ----
F(p) == LET Z(x) == INSTANCE C IN TRUE
H == p
---- MODULE C ----
====
W == INSTANCE C
====
