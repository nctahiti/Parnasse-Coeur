"""Fix listBlocs breadcrumb for non-empty etID case."""
import re

FILE = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\tools\parnasse.go"

with open(FILE, 'r', encoding='utf-8') as f:
    content = f.read()

old = '\tvar sb strings.Builder\n\tsb.WriteString(fmt.Sprintf("%d bloc(s) :\\n", len(blocs)))'
new = '\tbc := e.breadcrumb(libID, etID, "")\n\tvar sb strings.Builder\n\tsb.WriteString(fmt.Sprintf("%d bloc(s) dans %s :\\n", len(blocs), bc))'

count = content.count(old)
print(f"Found {count} occurrence(s) of pattern")

if count > 0:
    # Replace only the LAST occurrence (the one at etID != "")
    if count == 2:
        # Replace the second occurrence
        idx = content.rfind(old)
        content = content[:idx] + content[idx:].replace(old, new, 1)
    else:
        content = content.replace(old, new, 1)
    
    with open(FILE, 'w', encoding='utf-8', newline='\r\n') as f:
        f.write(content)
    print("OK")
else:
    # Try finding without newline (maybe different line ending)
    alt = '\tvar sb strings.Builder\r\n\tsb.WriteString(fmt.Sprintf("%d bloc(s) :\\n", len(blocs)))'
    if alt in content:
        print("Found with CRLF, replacing...")
        alt_new = '\tbc := e.breadcrumb(libID, etID, "")\r\n\tvar sb strings.Builder\r\n\tsb.WriteString(fmt.Sprintf("%d bloc(s) dans %s :\\n", len(blocs), bc))'
        content = content.replace(alt, alt_new, 1)
        with open(FILE, 'w', encoding='utf-8', newline='\r\n') as f:
            f.write(content)
        print("OK - CRLF version")
    else:
        print("NOT FOUND at all")
        for m in re.finditer(r'"%d bloc\(s\)', content):
            p = m.start()
            ctx = content[max(0,p-50):p+30]
            print(f"  Found at {p}: {repr(ctx)}")
