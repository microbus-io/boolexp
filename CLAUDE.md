# CLAUDE.md

## Commits

- Do not add a `Co-Authored-By` line, or any other attribution to Claude, to commit messages.

## Design Rationale

### `Unknown` tells what is possible, and must never miss it

`Eval` with `Unknown` is false only if no value of the symbol makes the expression true. Microbus refuses a request by
it before the arguments are known, so a false that is wrong locks out a caller who should get in. A true that is wrong does
little harm, since the expression is evaluated again once the symbol is known. So each comparison is taken on its own, and
`in.x==1 && in.x==2` is true. `TestUnknown_Sound` checks random expressions against all combinations of a few values.

- **Do not reduce a condition to a boolean before the end.** A condition on an unknown value can go either way, and so can
  its negation, but as a boolean it would be true and `!in.x` false. So `test` returns an `outcome`, the set of possible results: `never`,
  `always` or `either`, which `!` leaves as it is. Only `Eval` turns it into a boolean. A condition that is the operand of a
  comparison, as in `(in.x==1)==false`, is `Unknown` itself if it is `either`.
- **Do not drop the outcome of a condition that can also fail.** With a malformed regexp in `bad`, `!(in.x && a=~bad)` is true if
  `in.x` is false. So `test` returns the outcome along with the error, and `Eval` fails only if the expression cannot be true.
- **Evaluate each node once.** Evaluating a condition for true and again for false doubles the work at each level of
  parentheses, with or without an unknown value. `TestEval_NestedConditions` would not finish.
- **`Unknown` stands for a value, not for a missing one,** so `tid==in.tid` is false without a `tid`. `!=` is the exception: a
  missing symbol is not equal to a value, so `tid!=in.tid` can be true.
- **It cannot be encoded to JSON,** where it would turn into an ordinary value that matches nothing. So it fails in a struct,
  which `Normalize` encodes.

### Two missing symbols do not compare

`a==b` is false if both are missing, as `a->b` is if `b` is. An expression that matches a claim with an argument would otherwise
be true for a caller who has neither. `a!=b` is false then too, like `=~` and `!~`, which are both false for a value that is not
a string. The literal `nil` is not a missing symbol: `a==nil` checks for one. Neither is the `nil` that `len` returns for a value
with no length.
