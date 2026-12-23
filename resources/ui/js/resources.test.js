// Run with: node --test resources/ui/js/resources.test.js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { getElement, installDom, settle } from './testdom.js';

installDom({ items: [], endpoints: [{ method: '<img src=x>', path: '/pets' }] });
const { show } = await import('./resources.js');

test('the service name and the method are text', async () => {
    show({ params: { name: '<img src=x>' } });
    await settle();

    const title = getElement('container-title');
    assert.equal(title.innerHTML, '');
    assert.equal(title.textContent, '/<img src=x> resources');

    const [row] = getElement('fixed-service-table-body').children;
    const methodCell = row.children[1];
    assert.equal(methodCell.innerHTML, '');
    assert.equal(methodCell.textContent, '<IMG SRC=X>');
});
