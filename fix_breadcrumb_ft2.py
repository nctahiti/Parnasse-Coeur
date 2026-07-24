"""Fix searchFulltext breadcrumb."""
FILE = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\tools\parnasse.go"

with open(FILE, 'r', encoding='utf-8') as f:
    content = f.read()

old = '\t\t\t\tmatches = append(matches, fmt.Sprintf("- %q  note_id=%s bloc_id=%s et_id=%s",'
new = '\t\t\t\tbc := e.breadcrumb(libID, et.ID, bl.ID)\n\t\t\t\tmatches = append(matches, fmt.Sprintf("- %q  [%s]  note_id=%s",'

if old not in content:
    print("NOT FOUND - checking content...")
    lines = content.split('\n')
    for i, line in enumerate(lines):
        if 'note_id=%s bloc_id=%s et_id=%s' in line:
            print(f"Line {i+1}: {repr(line)}")
            if i+1 < len(lines):
                print(f"Next:     {repr(lines[i+1])}")
else:
    content = content.replace(old, new)
    old2 = '\t\t\t\t\tn.Title, n.ID, bl.ID, et.ID))'
    new2 = '\t\t\t\t\tbc, n.Title, n.ID, bl.ID))'
    if old2 in content:
        content = content.replace(old2, new2)
    
    with open(FILE, 'w', encoding='utf-8', newline='\r\n') as f:
        f.write(content)
    print("OK - searchFulltext breadcrumb added")
