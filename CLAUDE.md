# CLAUDE.md

## Commits

- Do not add a `Co-Authored-By` line, or any other attribution to Claude, to commit messages.

## Design Rationale

### Two missing symbols do not compare

`a==b` is false if both are missing, as `a->b` is if `b` is. An expression that matches a claim with an argument would otherwise
be true for a caller who has neither. `a!=b` is false then too, like `=~` and `!~`, which are both false for a value that is not
a string. The literal `nil` is not a missing symbol: `a==nil` checks for one. Neither is the `nil` that `len` returns for a value
with no length.
