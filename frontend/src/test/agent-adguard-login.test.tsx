import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';

import AgentAdGuardLogin from '@/pages/nodes/AgentAdGuardLogin';
import AgentNodeFormModal from '@/pages/nodes/AgentNodeFormModal';
import type { NodeRecord } from '@/schemas/node';
import { HttpUtil, Msg } from '@/utils';

import { chooseSelectOption, renderWithProviders } from './test-utils';

afterEach(() => vi.restoreAllMocks());

const PASSWORD = 'correct horse battery';
const TITLE = 'AdGuard Home login';
const PASSWORD_BOX = 'New password, 8 characters or more';

function agentWithAdGuard(patch: Partial<NodeRecord> = {}): NodeRecord {
  return {
    id: 4,
    name: 'edge-4',
    kind: 'agent',
    address: 'a.example.com',
    port: 9443,
    enable: true,
    decoy: { mode: 'adguard', domain: 'home.example.com', port: 7443 },
    decoyState: { state: 'running', adguardUser: 'alice' },
    ...patch,
  };
}

function typePassword(value: string) {
  fireEvent.change(screen.getByLabelText(PASSWORD_BOX), { target: { value } });
}

describe('AgentAdGuardLogin', () => {
  it('names the login the node takes now, and where DNS-over-HTTPS answers', () => {
    renderWithProviders(<AgentAdGuardLogin node={agentWithAdGuard()} />);

    expect(screen.getByText(TITLE)).toBeTruthy();
    expect(screen.getByLabelText('Login')).toHaveProperty('value', 'alice');
    expect(screen.getByText('https://home.example.com/dns-query')).toBeTruthy();
    expect(screen.getByText(/127\.0\.0\.1:7443/)).toBeTruthy();
    expect(screen.getByText(/address above is for port 443/)).toBeTruthy();
  });

  it('says the node reports no login yet, with the two reasons it may have', () => {
    renderWithProviders(
      <AgentAdGuardLogin node={agentWithAdGuard({ decoyState: { state: 'starting' } })} />,
    );

    expect(screen.getByText(/reports no AdGuard Home login yet/)).toBeTruthy();
    expect(screen.getByLabelText('Login')).toHaveProperty('value', 'admin');
  });

  it('wants a password of 8 characters before it offers to change the login', () => {
    renderWithProviders(<AgentAdGuardLogin node={agentWithAdGuard()} />);
    const apply = screen.getByRole('button', { name: 'Change login' });

    expect(apply).toHaveProperty('disabled', true);
    typePassword('abc1234');
    expect(apply).toHaveProperty('disabled', true);
    typePassword('abc12345');
    expect(apply).toHaveProperty('disabled', false);
    fireEvent.change(screen.getByLabelText('Login'), { target: { value: '   ' } });
    expect(apply).toHaveProperty('disabled', true);
  });

  it('makes a password of its own on request, and shows it', () => {
    renderWithProviders(<AgentAdGuardLogin node={agentWithAdGuard()} />);

    fireEvent.click(screen.getByRole('button', { name: 'Generate' }));

    const box = screen.getByLabelText(PASSWORD_BOX) as HTMLInputElement;
    expect(box.value).toMatch(/^[A-Za-z0-9]{20}$/);
    expect(box.type).toBe('text');
    expect(screen.getByRole('button', { name: 'Change login' })).toHaveProperty('disabled', false);
  });

  it('sends the login to the node, then shows the new password once and clears the box', async () => {
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true, ''));
    renderWithProviders(<AgentAdGuardLogin node={agentWithAdGuard()} />);

    fireEvent.change(screen.getByLabelText('Login'), { target: { value: 'bob' } });
    typePassword(PASSWORD);
    fireEvent.click(screen.getByRole('button', { name: 'Change login' }));

    await screen.findByText(
      'The login is changed. Save the password: the panel will not show it again.',
    );
    expect(post).toHaveBeenCalledTimes(1);
    expect(post.mock.calls[0][0]).toBe('/panel/api/nodes/adguardLogin/4');
    expect(post.mock.calls[0][1]).toEqual({ user: 'bob', password: PASSWORD });
    // The route reads JSON, and the helper sends a form unless it is told otherwise.
    expect(post.mock.calls[0][2]).toMatchObject({
      headers: { 'Content-Type': 'application/json' },
    });
    expect(screen.getByText(PASSWORD)).toBeTruthy();
    expect(screen.getByLabelText(PASSWORD_BOX)).toHaveProperty('value', '');
  });

  it('keeps what was typed, and shows no new login, when the node refuses it', async () => {
    const post = vi
      .spyOn(HttpUtil, 'post')
      .mockResolvedValue(new Msg(false, 'AdGuard Home is not installed on this node yet'));
    renderWithProviders(<AgentAdGuardLogin node={agentWithAdGuard()} />);

    typePassword(PASSWORD);
    fireEvent.click(screen.getByRole('button', { name: 'Change login' }));

    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(/Save the password/)).toBeNull();
    expect(screen.getByLabelText(PASSWORD_BOX)).toHaveProperty('value', PASSWORD);
  });
});

// The dialog of a node, with a button that closes and reopens it the way a user does.
function ReopenedDialog({ node }: { node: NodeRecord }) {
  const [open, setOpen] = useState(true);
  return (
    <>
      <button type="button" onClick={() => setOpen((was) => !was)}>
        toggle
      </button>
      <AgentNodeFormModal open={open} node={node} save={vi.fn()} onOpenChange={setOpen} />
    </>
  );
}

describe('AgentNodeFormModal with an AdGuard Home decoy', () => {
  function holdNothing() {
    return vi.spyOn(HttpUtil, 'get').mockImplementation(async () => new Msg(true, '', []));
  }

  it('offers the login of AdGuard Home, and takes the offer away with the decoy', () => {
    holdNothing();
    renderWithProviders(
      <AgentNodeFormModal open node={agentWithAdGuard()} save={vi.fn()} onOpenChange={() => {}} />,
    );

    expect(screen.getByText(TITLE)).toBeTruthy();
    chooseSelectOption(screen.getByLabelText('Decoy site').id, 'None');
    expect(screen.queryByText(TITLE)).toBeNull();
  });

  it('offers no login for a decoy that is a page, or for none', () => {
    holdNothing();
    const page = agentWithAdGuard({
      decoy: { mode: 'template', template: 'parked', domain: 'home.example.com', port: 7443 },
    });
    const { unmount } = renderWithProviders(
      <AgentNodeFormModal open node={page} save={vi.fn()} onOpenChange={() => {}} />,
    );
    expect(screen.queryByText(TITLE)).toBeNull();
    unmount();

    renderWithProviders(
      <AgentNodeFormModal
        open
        node={agentWithAdGuard({ decoy: null })}
        save={vi.fn()}
        onOpenChange={() => {}}
      />,
    );
    expect(screen.queryByText(TITLE)).toBeNull();
  });

  it('drops the new password when the dialog is closed', async () => {
    // Opening the dialog again resets its form while rendering, which React warns about for the mounted fields.
    vi.spyOn(console, 'error').mockImplementation(() => {});
    holdNothing();
    vi.spyOn(HttpUtil, 'post').mockResolvedValue(new Msg(true, ''));
    renderWithProviders(<ReopenedDialog node={agentWithAdGuard()} />);

    typePassword(PASSWORD);
    fireEvent.click(screen.getByRole('button', { name: 'Change login' }));
    await screen.findByText(/Save the password/);

    fireEvent.click(screen.getByText('toggle'));
    fireEvent.click(screen.getByText('toggle'));
    expect(screen.queryByText(/Save the password/)).toBeNull();
    expect(screen.queryByText(PASSWORD)).toBeNull();
  });

  it('offers no login before the decoy of a page is switched to AdGuard Home and saved', () => {
    holdNothing();
    const page = agentWithAdGuard({
      decoy: { mode: 'template', template: 'parked', domain: 'home.example.com', port: 7443 },
    });
    renderWithProviders(
      <AgentNodeFormModal open node={page} save={vi.fn()} onOpenChange={() => {}} />,
    );

    chooseSelectOption(
      screen.getByLabelText('Decoy site').id,
      'AdGuard Home, which the node installs and runs',
    );
    expect(screen.queryByText(TITLE)).toBeNull();
  });
});
