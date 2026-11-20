const fs = require('fs');

const who = process.env['INPUT_WHO-TO-GREET'] || 'nobody';
const prefix = process.env['INPUT_GREETING-PREFIX'] || 'Hi';
const preToken = process.env['STATE_PRE_TOKEN'] || 'missing';
const greeting = `${prefix}, ${who}!`;

console.log(`MAIN_HOOK_RUNNING pre_token=${preToken}`);
console.log(`::notice::Greeting generated: ${greeting}`);
console.log('::add-mask::js-action-secret-77');
console.log('Leaked js-action-secret-77');

fs.appendFileSync(process.env.GITHUB_OUTPUT, `greeting=${greeting}\n`);
fs.appendFileSync(process.env.GITHUB_ENV, `JS_ACTION_ENV=set-by-js\n`);
fs.appendFileSync(process.env.GITHUB_STATE, `CLEANUP_FLAG=verified-cleanup\n`);
