"""Fix remaining breadcrumb for searchFulltext."""
FILE = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\tools\parnasse.go"

with open(FILE, 'r', encoding='utf-8') as f:
    lines = f.readlines()

# Find the matches = append line
for i, line in enumerate(lines):
    if 'matches = append(matches, fmt.Sprintf(' in line and 'note_id=%s bloc_id=%s et_id=%s' in line:
        old_line = line
        next_line = lines[i+1] if i+1 < len(lines) else ''
        
        # Replace the format string to include breadcrumb
        new_line = line.replace(
            'fmt.Sprintf("- %q  note_id=%s bloc_id=%s et_id=%s",',
            'fmt.Sprintf("- %q  [%s]  note_id=%s",'
        )
        new_line = new_line.replace('\tn.Title, n.ID, bl.ID, et.ID))', '\tbc, n.Title, n.ID, bl.ID))')
        
        # Also need to add bc variable before the if hit block
        # Find the 'if hit {' before this line
        for j in range(i-5, i):
            if 'if hit {' in lines[j]:
                lines[j] = lines[j].rstrip() + '\n\t\t\t\tbc := e.breadcrumb(libID, et.ID, bl.ID)\n'
                break
        
        lines[i] = new_line
        print(f"Fixed line {i+1}: {repr(new_line.strip()[:80])}")
        print(f"Next line: {repr(next_line.strip()[:80])}")
        break

with open(FILE, 'w', encoding='utf-8', newline='\r\n') as f:
    f.writelines(lines)
print("Saved")
