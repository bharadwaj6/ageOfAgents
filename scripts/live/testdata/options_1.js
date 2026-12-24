const test = require('tape');
const mri = require('../lib');

test('accept', t => {
	t.same(mri(['a', '--b', '--', '--c', 'd'], { '--': true }), { _: ['a'], b: true, '--': ['--c', 'd'] });
	t.same(mri(['a'], { '--': true }), { _: ['a'], '--': [] });
	t.same(mri(['a', '--', '--c']), { _: ['a', '--c'] });
	t.end();
});
