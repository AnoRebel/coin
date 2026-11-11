;; Trap fixture: reaching `unreachable` must surface as a trap, not an exit code.
(module
  (func (export "boom") (unreachable)))
