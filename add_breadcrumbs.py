#!/usr/bin/env python3
"""Add breadcrumbs to tool outputs in parnasse.go."""
import re

FILE = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\tools\parnasse.go"

with open(FILE, 'r', encoding='utf-8') as f:
    content = f.read()

changes = 0

# 1. readNote: add breadcrumb before "out := fmt.Sprintf("Note: %q"
old = 'out := fmt.Sprintf("Note: %q\\nContenu:\\n%s", note.Title, note.Content)'
new = '''bc := e.breadcrumb(libID, etID, blID)
\tout := fmt.Sprintf("Note: %q\\nChemin: %s\\nContenu:\\n%s", note.Title, bc, note.Content)'''
found = old in content
if found:
    content = content.replace(old, new)
    changes += 1
print(f"1. readNote: {'OK' if found else 'NOT FOUND'}")

# 2. listNotes: add breadcrumb 
old2 = '''var sb strings.Builder
\tsb.WriteString(fmt.Sprintf("%d note(s) (page offset=%d limit=%d sur %d total) :\\n", len(slice), offset, limit, len(notes)))'''
new2 = '''bc := e.breadcrumb(libID, etID, blID)
\tvar sb strings.Builder
\tsb.WriteString(fmt.Sprintf("%d note(s) dans %s (page offset=%d limit=%d sur %d total) :\\n", len(slice), bc, offset, limit, len(notes)))'''
found2 = old2 in content
if found2:
    content = content.replace(old2, new2)
    changes += 1
print(f"2. listNotes: {'OK' if found2 else 'NOT FOUND'}")

# 3. readNoteRange: add breadcrumb
old3 = '''var sb strings.Builder
\tsb.WriteString(fmt.Sprintf("Notes %d a %d sur %d total :\\n\\n", start+1, start+count, len(notes)))'''
new3 = '''bc := e.breadcrumb(libID, etID, blID)
\tvar sb strings.Builder
\tsb.WriteString(fmt.Sprintf("Notes %d a %d sur %d total -- %s :\\n\\n", start+1, start+count, len(notes), bc))'''
found3 = old3 in content
if found3:
    content = content.replace(old3, new3)
    changes += 1
print(f"3. readNoteRange: {'OK' if found3 else 'NOT FOUND'}")

# 4. searchRAG: add breadcrumb to each result
old4 = '''sb.WriteString(fmt.Sprintf("\\n[%d] %q (score %.2f)\\n", i+1, r.NoteTitle, r.Score))
\t\tsb.WriteString(fmt.Sprintf("    note_id=%s bloc_id=%s\\n", r.NoteID, r.BlocID))'''
new4 = '''bc := ""
\t\tif r.BlocID != "" {
\t\t\tbc = e.breadcrumb(libID, call.Args["etagere_id"], r.BlocID)
\t\t}
\t\tsb.WriteString(fmt.Sprintf("\\n[%d] %q (score %.2f)\\n", i+1, r.NoteTitle, r.Score))
\t\tsb.WriteString(fmt.Sprintf("    chemin: %s  note_id=%s\\n", bc, r.NoteID))'''
found4 = old4 in content
if found4:
    content = content.replace(old4, new4)
    changes += 1
print(f"4. searchRAG: {'OK' if found4 else 'NOT FOUND'}")

# 5. searchFulltext: add breadcrumb
old5 = '''matches = append(matches, fmt.Sprintf("- %q  note_id=%s bloc_id=%s et_id=%s",
\t\t\t\t\tn.Title, n.ID, bl.ID, et.ID))'''
new5 = '''bc := e.breadcrumb(libID, et.ID, bl.ID)
\t\t\t\tmatches = append(matches, fmt.Sprintf("- %q  [%s]  note_id=%s bloc_id=%s",
\t\t\t\t\tn.Title, bc, n.ID, bl.ID))'''
found5 = old5 in content
if found5:
    content = content.replace(old5, new5)
    changes += 1
print(f"5. searchFulltext: {'OK' if found5 else 'NOT FOUND'}")

# 6. listBlocs (no etagere_id given): add breadcrumb to etagere header
old6 = '''sb.WriteString(fmt.Sprintf("Etagere unique : %q (%s)\\n", et.Title, et.ID))'''
new6 = '''bc := e.breadcrumb(libID, et.ID, "")
\t\t\tsb.WriteString(fmt.Sprintf("Etagere unique : %q  [%s]  (%s)\\n", et.Title, bc, et.ID))'''
found6 = old6 in content
if found6:
    content = content.replace(old6, new6)
    changes += 1
print(f"6. listBlocs single: {'OK' if found6 else 'NOT FOUND'}")

# 7. listBlocs (multiple etageres): add breadcrumb 
old7 = '''if len(ets) == 1 {
\t\t\t// Une seule etagere : lister directement ses blocs'''

# Don't replace this part - the single etagere case is handled above

# 8. listBlocs (single etagere, multiple blocs view)
old8 = '''sb.WriteString(fmt.Sprintf("%d bloc(s) :\\n", len(blocs)))'''
new8 = '''bc := e.breadcrumb(libID, etID, "")
\tsb.WriteString(fmt.Sprintf("%d bloc(s) dans %s :\\n", len(blocs), bc))'''
# Only replace the second occurrence (inside the etID != "" block)
# We need to be more precise. Let me check what's around it.

print(f"\nTotal changes: {changes}")

with open(FILE, 'w', encoding='utf-8', newline='\r\n') as f:
    f.write(content)
