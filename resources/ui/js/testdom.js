// A stand-in for the DOM calls the UI makes, so its modules load under node --test.
class FakeElement {
    constructor() {
        this.children = [];
        this.style = {};
        this.classList = { add() {}, remove() {} };
        this.innerHTML = '';
        this.textContent = '';
    }
    append(...els) { this.children.push(...els); }
    appendChild(el) { this.children.push(el); }
    addEventListener() {}
}

const byId = {};

export const getElement = (id) => (byId[id] ??= new FakeElement());

export const installDom = (responses) => {
    globalThis.document = {
        getElementById: getElement,
        createElement: () => new FakeElement(),
        getElementsByClassName: () => [],
        querySelector: () => null,
        querySelectorAll: () => [],
    };
    globalThis.window = { location: { origin: 'http://localhost', search: '', hash: '' } };
    globalThis.appConfig = { serviceUrl: '/.services', historyUrl: '/.history', replayUrl: '/.replay' };
    globalThis.MutationObserver = class { observe() {} };
    globalThis.fetch = async () => ({ json: async () => responses });
    console.log = () => {};
};

export const settle = () => new Promise((resolve) => setTimeout(resolve, 0));
