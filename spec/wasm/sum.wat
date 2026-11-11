;; Gas-accounting fixture: a counted loop with one arithmetic operation.
(module
  (func (export "sum") (param $n i64) (result i64)
    (local $i i64)
    (local $acc i64)
    (block $done
      (loop $loop
        (br_if $done (i64.ge_s (local.get $i) (local.get $n)))
        (local.set $acc (i64.add (local.get $acc) (local.get $i)))
        (local.set $i (i64.add (local.get $i) (i64.const 1)))
        (br $loop)))
    (local.get $acc)))
