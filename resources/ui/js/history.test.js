// Run with: node --test resources/ui/js/history.test.js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { getElement, installDom, settle } from './testdom.js';

installDom({ items: [] });
const { show } = await import('./history.js');

test('the service name in the title is text', async () => {
    show({ params: { name: '<img src=x>' } });
    await settle();

    const title = getElement('container-title');
    assert.equal(title.innerHTML, '');
    assert.equal(title.textContent, '/<img src=x> history');
});
