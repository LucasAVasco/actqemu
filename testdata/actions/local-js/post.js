const flag = process.env['STATE_CLEANUP_FLAG'] || 'missing';
console.log(`POST_HOOK_RUNNING cleanup_flag=${flag}`);
