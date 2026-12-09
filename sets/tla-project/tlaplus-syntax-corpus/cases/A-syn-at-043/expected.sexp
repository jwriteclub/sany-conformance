
(source_file (module (header_line) name: (identifier) (header_line)
  (operator_definition name: (identifier) (def_eq)
    definition: (tuple_literal (langle_bracket) (nat_number) (rangle_bracket)))
  (operator_definition name: (identifier) (def_eq)
    definition: (except expr_to_update: (identifier_ref)
      (except_update
        update_specifier: (except_update_specifier
          (except_update_fn_appl (nat_number)))
        new_val: (finite_set_literal
          (bound_infix_op
            lhs: (tuple_literal (langle_bracket) (prev_func_val) (rangle_bracket))
            symbol: (in)
            rhs: (finite_set_literal
              (tuple_literal (langle_bracket) (nat_number) (rangle_bracket))))))))
(double_line)))
