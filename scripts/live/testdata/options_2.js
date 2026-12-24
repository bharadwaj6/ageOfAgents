const test = require('tape');
const mri = require('../lib');

test('accept', t => {
	t.same(mri(['-a', '1', 'run', '--b', '2'], { stopEarly: true }), { _: ['run', '--b', '2'], a: 1 });
	t.same(mri(['run', '--b'], { stopEarly: true }), { _: ['run', '--b'] });
	t.same(mri(['--a', '--b=2'], { stopEarly: true }), { _: [], a: true, b: 2 });
	t.same(mri(['run', '--b', '2']), { _: ['run'], b: 2 });
	t.end();
});
