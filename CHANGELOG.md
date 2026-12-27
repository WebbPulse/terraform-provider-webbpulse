# Changelog

## 0.5.0

- `webbpulse_variable` gains the write-only `value_wo` argument and its
  `value_wo_version` companion (Terraform 1.11 or later). The value is sent to
  the API on create and whenever `value_wo_version` changes, and never lands in
  the plan or the state; refresh never reads it back, even for a non-sensitive
  variable the API would return. `value` is now optional, and exactly one of
  `value` and `value_wo` must be set. Moving an existing variable from `value`
  to `value_wo` is an in-place update that clears `value` from state.
