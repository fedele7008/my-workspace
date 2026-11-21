# Committed shell name lists

`<lane>-<shell>-<builtins|reserved>.txt`: the builtins and reserved words of each
shell in each test lane, one name per line, sorted. They are generated, never
hand-edited:

    make gen-shell-names

The target runs `TestDumpShellNames` in every lane image and feeds the output to
`tools/shellnames-gen`. `TestShellNamesDrift` fails a lane whose real shells no
longer match the committed lists. See D-05 and D-19 in the phase context.
