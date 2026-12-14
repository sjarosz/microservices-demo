// The modal for AIC journeys. Ping's journey-client runs the journey, through the BFF; this file only draws each
// step and passes the answers back. Any element with data-journey opens it.
import { callbackType, journey } from '@forgerock/journey-client';
import { QRCode } from '@forgerock/journey-client/qr-code';
import qrcode from 'qrcode-generator';
import type {
  AttributeInputCallback, BaseCallback, ChoiceCallback, JourneyClient, JourneyStep, NameCallback,
  PasswordCallback, PollingWaitCallback,
  TermsAndConditionsCallback, TextOutputCallback, ValidatedCreatePasswordCallback, ValidatedCreateUsernameCallback,
} from '@forgerock/journey-client/types';

const SIGN_IN = 'Cymbal-SignIn';
const REGISTER = 'Cymbal-Register';
const CONTACT = 'Cymbal-Contact';
const PASSWORD = 'Cymbal-Password';
const PUSH_SETUP = 'Cymbal-PushSetup'; // enrolls the client's phone
const AGENT = 'Cymbal-AgentSignIn'; // for a personal agent's request, on the connect page
const WELLKNOWN = '/am/oauth2/realms/root/realms/alpha/.well-known/openid-configuration';

const SUBMIT: Record<string, string> = { [SIGN_IN]: 'Sign in', [REGISTER]: 'Open account', [CONTACT]: 'Save', [PASSWORD]: 'Continue',
  [AGENT]: 'Continue' };
const OPENING: Record<string, string> = { [SIGN_IN]: 'Sign in', [REGISTER]: 'Open an account', [CONTACT]: 'Edit profile', [PASSWORD]: 'Change password',
  [PUSH_SETUP]: 'Set up phone approval', [AGENT]: 'Sign in' };
const SAVED: Record<string, string> = { [CONTACT]: 'Your details are saved.', [PASSWORD]: 'Your password is changed.',
  [PUSH_SETUP]: 'Your phone is set up. You can approve requests on it now.' };
const TRY_AGAIN: Record<string, string> = {
  [SIGN_IN]: "That username and password don't match. Try again.",
  [PASSWORD]: "That isn't your current password. Try again.",
  [AGENT]: "That username and password don't match. Try again.",
};
const ENDED: Record<string, string> = {
  [SIGN_IN]: "We couldn't sign you in. Check your details, or try again later.",
  [REGISTER]: "We couldn't open your account. Try again later.",
  [CONTACT]: "We couldn't save your details. Try again later.",
  [PASSWORD]: "We couldn't change your password. Try again later.",
  [PUSH_SETUP]: "We couldn't set up your phone. The request may have timed out or been declined.",
  [AGENT]: "We couldn't sign you in. Your phone must be set up for approvals first: sign in to Cymbal and choose Set up phone approval.",
};
const AUTOCOMPLETE: Record<string, string> = {
  givenName: 'given-name', sn: 'family-name', mail: 'email', telephoneNumber: 'tel', postalAddress: 'address-line1',
  city: 'address-level2', stateProvince: 'address-level1', postalCode: 'postal-code', country: 'country-name',
};
const LABEL: Record<string, string> = {
  givenName: 'First name', sn: 'Last name', mail: 'Email', telephoneNumber: 'Phone', postalAddress: 'Address',
  stateProvince: 'State or province', postalCode: 'Postal code',
};
const INPUT_TYPE: Record<string, string> = { mail: 'email', telephoneNumber: 'tel' };

type Field = { element: HTMLElement; apply: () => void };

let client: Promise<JourneyClient> | undefined;
function getClient(): Promise<JourneyClient> {
  client ??= journey({ config: { serverConfig: { wellknown: location.origin + WELLKNOWN } } });
  client.catch(() => { client = undefined; }); // a failure isn't kept, so the next try starts over
  return client;
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, props: Partial<HTMLElementTagNameMap[K]> = {},
  ...children: (Node | string)[]): HTMLElementTagNameMap[K] {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}

// What AIC says about an answer it refused, in words a client can act on.
function problemOf(cb: BaseCallback): string {
  const failed = (cb as unknown as { getFailedPolicies?: () => unknown[] }).getFailedPolicies?.() ?? [];
  const texts = failed.map((raw) => {
    const p = (typeof raw === 'string' ? JSON.parse(raw) : raw) as
      { policyRequirement: string; params?: Record<string, unknown> };
    const n = (key: string) => String(p.params?.[key] ?? '');
    switch (p.policyRequirement) {
      case 'REQUIRED': return 'Fill this in.';
      case 'UNIQUE': return 'This is already taken. Choose another.';
      case 'VALID_EMAIL_ADDRESS_FORMAT': return 'Enter an email address, such as name@example.com.';
      case 'VALID_USERNAME': return "This username can't be used. Choose another.";
      case 'CANNOT_CONTAIN_CHARACTERS': return "Some of these characters aren't allowed.";
      case 'MIN_LENGTH': return `Use at least ${n('minLength')} characters.`;
      case 'MAX_LENGTH': return `Use at most ${n('maxLength')} characters.`;
      case 'LENGTH_BASED': return `Use at least ${n('min-password-length')} characters.`;
      case 'CHARACTER_SET': return 'Mix upper and lower case letters, numbers and symbols.';
      case 'DICTIONARY': return 'This is too easy to guess. Choose another.';
      default: return "This can't be used. Choose another.";
    }
  });
  return [...new Set(texts)].join(' ');
}

function inputField(id: string, label: string, props: Partial<HTMLInputElement>, cb: BaseCallback,
  set: (value: string) => void): Field {
  const input = el('input', { id, name: id, type: 'text', ...props });
  const box = el('div', {}, el('label', { htmlFor: id, textContent: label }), input);
  const problem = problemOf(cb);
  if (problem) {
    input.setAttribute('aria-invalid', 'true');
    input.setAttribute('aria-describedby', `${id}-problem`);
    box.append(el('p', { id: `${id}-problem`, className: 'bff-field-problem', textContent: problem }));
  }
  return { element: box, apply: () => set(input.value) };
}

// One field per question. undefined means this modal can't ask it.
function fieldFor(cb: BaseCallback, id: string, name: string): Field | undefined {
  switch (cb.getType()) {
    case callbackType.NameCallback: {
      const c = cb as NameCallback;
      return inputField(id, 'Username', { autocomplete: 'username', required: true, autocapitalize: 'none' }, c,
        (v) => c.setName(v));
    }
    case callbackType.PasswordCallback: {
      const c = cb as PasswordCallback;
      return inputField(id, name === SIGN_IN || name === AGENT ? 'Password' : 'Current password',
        { type: 'password', autocomplete: 'current-password', required: true }, c,
        (v) => c.setPassword(v));
    }
    case callbackType.ValidatedCreateUsernameCallback: {
      const c = cb as ValidatedCreateUsernameCallback;
      return inputField(id, c.getPrompt(), { autocomplete: 'username', required: true, autocapitalize: 'none' }, c,
        (v) => c.setName(v));
    }
    case callbackType.ValidatedCreatePasswordCallback: {
      const c = cb as ValidatedCreatePasswordCallback;
      return inputField(id, name === PASSWORD ? 'New password' : 'Password', { type: 'password', autocomplete: 'new-password', required: true }, c,
        (v) => c.setPassword(v));
    }
    case callbackType.StringAttributeInputCallback: {
      const c = cb as AttributeInputCallback<string>;
      return inputField(id, LABEL[c.getName()] ?? c.getPrompt(), {
        type: INPUT_TYPE[c.getName()] ?? 'text', required: c.isRequired(),
        value: c.getOutputByName<string | null>('value', null) ?? '', // what AIC has now
        autocomplete: (AUTOCOMPLETE[c.getName()] ?? 'off') as AutoFill,
      }, c, (v) => c.setValue(v));
    }
    case callbackType.TermsAndConditionsCallback: {
      const c = cb as TermsAndConditionsCallback;
      const box = el('input', { id, type: 'checkbox', required: true });
      return {
        element: el('div', {},
          el('details', {}, el('summary', { textContent: 'Read the terms' }),
            el('div', { className: 'bff-terms', textContent: c.getTerms() })),
          el('label', { className: 'check', htmlFor: id }, box, 'I accept the terms')),
        apply: () => c.setAccepted(box.checked),
      };
    }
    case callbackType.ChoiceCallback: {
      const c = cb as ChoiceCallback;
      const select = el('select', { id }, ...c.getChoices().map((t) => el('option', { textContent: t })));
      return {
        element: el('div', {}, el('label', { htmlFor: id, textContent: c.getPrompt() }), select),
        apply: () => c.setChoiceIndex(select.selectedIndex),
      };
    }
    case callbackType.TextOutputCallback:
      return { element: el('p', { textContent: (cb as TextOutputCallback).getMessage() }), apply: () => {} };
    default:
      return undefined;
  }
}

function reload(): void {
  // The confirmation page answers a form, so it can't be loaded again.
  if (location.pathname.endsWith('/proposal/invest')) location.assign('/');
  else location.replace(location.pathname + location.search);
}

function openJourney(name: string): void {
  const title = el('h2', { id: 'bff-title', tabIndex: -1, textContent: OPENING[name] ?? '' });
  const close = el('button', { type: 'button', className: 'bff-close', textContent: '×' });
  close.setAttribute('aria-label', 'Close');
  const body = el('div');
  const dialog = el('dialog', { className: 'bff-modal' }, el('header', {}, title, close), body);
  dialog.setAttribute('aria-labelledby', title.id);
  close.onclick = () => dialog.close();
  dialog.onclose = () => dialog.remove(); // answers typed so far go with it
  document.body.append(dialog);
  dialog.showModal();

  const problemBox = (message: string) => {
    const p = el('p', { className: 'bff-problem', textContent: message });
    p.setAttribute('role', 'alert');
    return p;
  };

  const restart = (message: string) => {
    delete body.dataset.waiting;
    const again = el('button', { type: 'button', className: 'button', textContent: 'Start again' });
    again.onclick = () => void run(undefined);
    body.replaceChildren(problemBox(message), el('form', {}, again));
    again.focus();
  };

  // The journey is waiting for the client's phone. Ask again after a while, until it has an answer.
  const drawWaiting = (step: JourneyStep, wait: PollingWaitCallback) => {
    const uri = QRCode.isQRCodeStep(step) ? QRCode.getQRCodeData(step).uri : '';
    const message = wait.getMessage();
    if (body.dataset.waiting !== uri + message) { // drawn once, so it doesn't flicker or lose focus
      body.dataset.waiting = uri + message;
      const form = el('form');
      title.textContent = uri ? 'Set up phone approval' : 'Check your phone';
      if (uri) {
        const code = qrcode(0, 'M');
        code.addData(uri);
        code.make();
        form.append(el('p', { textContent: 'Scan this code with your authenticator app.' }),
          el('img', { className: 'bff-qr', src: code.createDataURL(5, 12), alt: 'QR code for your authenticator app' }),
          el('p', { className: 'note' }, 'On your phone already? ', el('a', { href: uri, textContent: 'Open the app' }), '.'));
      } else {
        const p = el('p', { textContent: message });
        p.setAttribute('role', 'status');
        form.append(p);
      }
      body.replaceChildren(form);
      title.focus();
    }
    setTimeout(() => { if (dialog.isConnected) void run(step); }, wait.getWaitTime());
  };

  const draw = (step: JourneyStep, refused: boolean) => {
    const wait = step.getCallbacksOfType<PollingWaitCallback>(callbackType.PollingWaitCallback)[0];
    if (wait) {
      drawWaiting(step, wait);
      return;
    }
    delete body.dataset.waiting;
    const fields = step.callbacks.map((cb, i) => fieldFor(cb, `bff-${i}`, name));
    if (fields.some((f) => !f)) {
      console.error('This step has a question the modal cannot ask:', step.callbacks.map((c) => c.getType()));
      restart("Something went wrong on our side, so we can't continue here.");
      return;
    }
    title.textContent = step.getHeader() || title.textContent;
    const submit = el('button', { type: 'submit', className: 'button', textContent: SUBMIT[name] ?? 'Continue' });
    const form = el('form', {}, ...fields.map((f) => f!.element), submit);
    const marked = form.querySelector<HTMLElement>('[aria-invalid=true]');
    if (refused) form.prepend(problemBox(marked ? 'Check the marked answers.' : TRY_AGAIN[name] ?? 'Check your answers and try again.'));
    form.onsubmit = (event) => {
      event.preventDefault();
      submit.disabled = true;
      fields.forEach((f) => f!.apply());
      void run(step);
    };
    body.replaceChildren(form);
    if (name === SIGN_IN || name === REGISTER) {
      const other = name === SIGN_IN ? REGISTER : SIGN_IN;
      const link = el('button', { type: 'button', textContent: other === SIGN_IN ? 'Sign in' : 'Open an account' });
      link.onclick = () => { dialog.close(); openJourney(other); };
      body.append(el('p', { className: 'bff-switch' }, other === SIGN_IN ? 'Already a client? ' : 'New to Cymbal? ', link));
    }
    (marked ?? form.querySelector<HTMLElement>('input, select') ?? title).focus();
  };

  // A change is saved: say so, and load the page again when the client is done reading.
  const saved = () => {
    const done = el('button', { type: 'button', className: 'button', textContent: 'Done' });
    done.onclick = () => dialog.close();
    dialog.addEventListener('close', reload);
    const message = el('p', { textContent: SAVED[name] });
    message.setAttribute('role', 'status');
    body.replaceChildren(message, el('form', {}, done));
    done.focus();
  };

  // Starts the journey, or sends the answers to a step, and shows what comes next.
  const run = async (answered: JourneyStep | undefined) => {
    if (!answered) body.replaceChildren(el('p', { textContent: 'One moment…' }));
    try {
      const c = await getClient();
      const next = answered ? await c.next(answered) : await c.start({ journey: name });
      if (!dialog.isConnected && !('type' in next && next.type === 'LoginSuccess')) return;
      if ('error' in next) {
        restart("We can't reach sign-in right now. Try again in a minute.");
      } else if (next.type === 'Step') {
        draw(next, answered !== undefined && next.getHeader() === answered.getHeader());
      } else if (next.type === 'LoginSuccess') {
        if (SAVED[name] && dialog.isConnected) saved();
        else reload();
      } else {
        const code = Number(next.payload.code);
        restart(code === 401 ? ENDED[name] ?? 'That didn’t work. Try again later.' : next.payload.message ?? ENDED[name]);
      }
    } catch (err) {
      console.error(err);
      restart("We can't reach sign-in right now. Try again in a minute.");
    }
  };
  void run(undefined);
}

document.addEventListener('click', (event) => {
  const opener = (event.target as Element).closest<HTMLElement>('[data-journey]');
  const menu = document.querySelector<HTMLDetailsElement>('.bff-menu[open]');
  if (menu && (opener || !menu.contains(event.target as Node))) menu.open = false;
  if (opener) openJourney(opener.dataset.journey!);
});

// The connect page has nothing else to do first.
document.querySelector<HTMLElement>('[data-journey][data-open]')?.click();
