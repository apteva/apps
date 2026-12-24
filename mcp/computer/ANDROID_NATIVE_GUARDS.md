# Guarded Android native input

Check the exact foreground package, visible screen markers and unique target
before native input. `native_values` asserts exact values of unique fields,
such as the active account header. `native_read` returns only a selected,
bounded regular field. `native_read_list` returns the visible text of one
named scrollable list and nothing outside it; it never taps, rechecks the
screen markers and value guards on every screen, skips text-entry and password
fields, and is bounded to 50 rows, 40 strings per row, 64 KB and about 25 s.
Regular typing, replacement and reads reject password fields. Secure input uses the separate private path described in [the secure-input notes](internal/browser/mobile/ANDROID_SECURE_INPUT.md).

For repeated Android form IDs, use an exact direct-child path such as
`com.example:id/bio > com.example:id/form > android.widget.EditText`.
Paths are bounded to eight segments and must identify one visible enabled
target. For a repeated control inside list entries that are not clickable rows,
`native_tap` and `native_read` accept `native_container`: `ITEM >> PART` is
resolved inside the one entry containing ITEM, and the tapped point must
lie inside the list. A tap never lands on another clickable control nested in
the target's row: it moves to a free part of the matched element or is refused. `native_scroll_to` with `native_rows: "items"` resolves
its target the same way. Disabled layout containers do not disable enabled Android children;
the actionable target's own enabled state is checked.

With Mobile 0.13.2+, displayed Android hints still match screen markers and
targets. Reads, value guards, typing and clear verification treat the field as
empty. If Android keeps reporting a visible hint after input, nonempty text
remains a real value whenever the hint is missing or differs from the text.
When Android explicitly reports that the hint is hidden, matching
user-entered text remains a real value.

ADB text replacement checks the focused package/resource/current value before
clearing, then verifies the resulting text. `native_type` accepts printable
ASCII except percent, up to 3000 bytes including LF line breaks. It starts
only in an empty editable field. Each text piece is at most 40 bytes, split
at a space when possible. Each LF sends Enter only in a field that Android
reports as multiline through Mobile 0.14.0+. After each piece or Enter,
Computer waits one second and checks focus, field identity and the entire
typed prefix. A space reported in place of an LF is accepted for multiline
editable fields.
If the field shows a matching prefix, Computer checks it again every 300 ms.
Once part of the current piece has appeared and the prefix has stopped growing
for 1.5 seconds, Computer can send just the missing suffix up to twice per
piece. It never repeats Enter or a whole piece. A changed field, lost focus,
failed guard, shorter prefix, unexpected text or transport error stops typing.
The interruption count covers fully verified pieces. Inspect before retrying.

Allow time for pacing and a screen read per piece. The Computer request limit
for Android drafts over 256 bytes or with line breaks is ten minutes. Earlier
caller deadlines still apply.

`native_replace` accepts up to 4096
bytes of any text without line breaks or control characters (tab allowed);
Unicode or text over 256 bytes needs Mobile 0.11.0+ (`replace_text_resizable`),
which lets the field wrap and change height. After input, Computer confirms the
one focused field is the same field (same class, and the same resource ID, or
for an anonymous field the same left and right edges with an overlapping
vertical range) and holds the new text, so a field found by a placeholder that
disappears still verifies. Other screen markers and account guards are
rechecked.
Anonymous Android edit fields are bound to the freshly focused class, bounds
and current value. `native_clear` explicitly restores an empty field; it never
interprets an omitted replacement value as permission to erase text.

Released in Computer 0.12.0. The iOS native guard implementation remains supported.
