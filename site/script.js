const snippets = {
  binary: `# Download the latest release (linux | darwin, amd64 | arm64)\nbase=https://github.com/sc0Vu/funda-cli/releases/latest/download\ncurl -fsSLO $base/funda_linux_amd64.tar.gz\ntar -xzf funda_linux_amd64.tar.gz\nsudo mv funda_linux_amd64/funda /usr/local/bin/\n\n# Discover, fetch details, search\nfunda sync --category rent\nfunda enrich --city amstelveen --category rent --limit 25\nfunda search --postcode 1181-1189 --max-price 1800`,
  docker: `# Clone the repository\ngit clone https://github.com/sc0vu/funda-cli.git\ncd funda-cli\n\n# Create your local configuration\ncp examples/monitor.json monitor.json\nmkdir -p data\n\n# Configure your credentials, then launch\ndocker compose up -d --build`,
  go: `# Clone and build (Go 1.25+)\ngit clone https://github.com/sc0vu/funda-cli.git\ncd funda-cli\ngo build -o funda ./cmd/funda\n\n# Discover listings\n./funda sync --category rent --profile chrome\n\n# Search your local database\n./funda search --city utrecht --postcode 3511-3514 --category rent`,
  agent: `# Install the funda-cli skill for Claude Code\nmkdir -p ~/.claude/skills/funda-cli\ncurl -fsSL https://raw.githubusercontent.com/sc0Vu/funda-cli/main/skills/funda-cli/SKILL.md \\\n  -o ~/.claude/skills/funda-cli/SKILL.md\n\n# Other agents: load skills/funda-cli/ as an Agent Skill,\n# or paste SKILL.md into the agent's instructions.\n\n# Then ask, e.g.\n# "Find rentals under 1800 euro in postcodes 1181-1189"`
};
const code = document.getElementById('install-code');
const copy = document.getElementById('copy-command');
let current = 'binary';
function escapeHTML(s) { return s.replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;'); }
function showSnippet(tab) {
  current = tab;
  code.innerHTML = snippets[tab].split('\n').map(line => line.startsWith('#') ? `<span class="code-comment">${escapeHTML(line)}</span>` : escapeHTML(line)).join('\n');
  document.querySelectorAll('.code-tab').forEach(btn => {
    const active = btn.dataset.tab === tab;
    btn.classList.toggle('active', active);
    btn.setAttribute('aria-selected', String(active));
  });
  copy.innerHTML = 'Copy <span>⧉</span>';
}
document.querySelectorAll('.code-tab').forEach(btn => btn.addEventListener('click', () => showSnippet(btn.dataset.tab)));
copy.addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText(snippets[current]);
    copy.textContent = 'Copied ✓';
  } catch {
    copy.textContent = 'Select text to copy';
  }
});
