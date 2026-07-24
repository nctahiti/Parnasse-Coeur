import os

path = r'C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\loop.go'
with open(path, 'r', encoding='utf-8') as f:
    content = f.read()

original_len = len(content)

# Fix 1: replace the } } artifact
artifact = 'return result\n\t\t}\t\t}'
fix = 'return result\n\t\t}'
content = content.replace(artifact, fix)

# Fix 2: remove the orphan if !hadCompletion block
orphan = '\n\n\t\t\tif !hadCompletion {\n\n\t\t\t\temit(LoopStep{Iter: iter, Type: StepDone, Content: result.Summary})\n\n\t\t\t}\n\n\t\t\tresult.Steps = steps\n\n\t\t\tresult.Duration = time.Since(start)\n\n\t\t\tlog.Printf("[Loop] DONE iter=%d actions=%d (completion=%v)", iter, result.ActionsCount, hadCompletion)\n\n\t\t\treturn result\n\n\t\t}\n\n'
content = content.replace(orphan, '')

removed = original_len - len(content)
print(f"Original length: {original_len}")
print(f"New length: {len(content)}")
print(f"Removed: {removed} chars")

with open(path, 'w', encoding='utf-8') as f:
    f.write(content)

# Verify
had_count = content.count('hadCompletion')
print(f"Remaining 'hadCompletion' references: {had_count}")

# Show lines with hadCompletion
lines = content.split('\n')
for i, line in enumerate(lines, 1):
    if 'hadCompletion' in line:
        print(f"  Line {i}: {line.strip()[:80]}")
