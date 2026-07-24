"""Remove dead __ prefix detection from loop.go."""
FILE = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\loop.go"

with open(FILE, 'r', encoding='utf-8') as f:
    content = f.read()

old = '\t\t\tif strings.HasPrefix(val, "__") {\n\t\t\t\terrMsg += "\n\n" + fmt.Sprintf("Astuce : %s=%q contient encore des doubles underscores. Les noms d\'etageres n\'utilisent plus ce format. Utilise directement le nom (ex: resultats, memoire, bureau).", key, val)\n\t\t\t\tbreak\n\t\t\t}\n\t\t\tif len(val) < 36 {'

# Use a different approach: find and replace based on the pattern
import re
pattern = r'\t\t\tif strings\.HasPrefix\(val, "__"\) \{[^}]*\}[^}]*\}\n\t\t\tif len\(val\) < 36 \{'

# Actually let me just search for the exact text
idx = content.find('if strings.HasPrefix(val, "__")')
if idx >= 0:
    # Find the matching if block
    lines = content[:idx].split('\n')
    line_start = len(lines) - 1
    # Find the end of this block (next 'if len(val) < 36')
    idx2 = content.find('if len(val) < 36 {', idx)
    if idx2 >= 0:
        # Start from before the __ check
        start_bol = content.rfind('\n', 0, idx) + 1
        # Replace everything from start_bol to just before idx2
        replacement = '\t\t\tif len(val) < 36 {'
        content = content[:start_bol] + replacement + content[idx2:]
        with open(FILE, 'w', encoding='utf-8', newline='\r\n') as f:
            f.write(content)
        print(f"OK - removed __ detection block")
    else:
        print("Could not find 'if len(val) < 36'")
else:
    print("No __ detection found (already cleaned)")
