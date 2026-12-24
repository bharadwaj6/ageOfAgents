const test = require('tape');
const mri = require('../lib');

test('accept', t => {
	t.same(mri(['--n', '12'], { number: 'n' }), { _: [], n: 12 });
	t.ok(Number.isNaN(mri(['--n', 'abc'], { number: 'n' }).n), 'not a number');
	t.ok(Number.isNaN(mri(['--n'], { number: ['n'] }).n), 'no value');
	t.same(mri(['--n', '1', '--n', '2'], { number: ['n'] }), { _: [], n: [1, 2] });
	const aliased = mri(['--num', 'x'], { number: 'n', alias: { n: 'num' } });
	t.ok(Number.isNaN(aliased.n) && Number.isNaN(aliased.num), 'aliases');
	t.same(mri(['--s', 'abc'], { number: 'n' }), { _: [], s: 'abc' });
	t.end();
});
