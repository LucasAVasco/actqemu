const fs = require('fs');

console.log('PRE_HOOK_RUNNING');
fs.appendFileSync(process.env.GITHUB_STATE, 'PRE_TOKEN=ready-from-pre\n');
