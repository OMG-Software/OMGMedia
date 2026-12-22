// Decides between the app, the login form and first-run setup.

import { useMutation, useQuery } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { Outlet } from 'react-router';
import { call, type User } from '../api';
import { forgetUser, meQuery } from '../data';
import { Field } from '../parts/Field';
import { Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';

export function Session() {
  const me = useQuery(meQuery);
  if (me.error) return <Problem error={me.error} retry={() => void me.refetch()} />;
  if (me.data === undefined) return null;
  return me.data ? <Outlet /> : <Welcome />;
}

function Welcome() {
  const setup = useQuery({
    queryKey: ['setup'],
    queryFn: () => call<{ needed: boolean; code_needed: boolean }>('GET', '/setup'),
    staleTime: 0,
  });
  if (setup.error) return <Problem error={setup.error} retry={() => void setup.refetch()} />;
  if (!setup.data) return null;
  return setup.data.needed ? <Setup codeNeeded={setup.data.code_needed} /> : <Login />;
}

function Welcoming({ title, children }: { title: string; children: ReactNode }) {
  useTitle(title);
  return (
    <main className="welcome">
      <img src="/favicon.svg" alt="" width="48" height="48" />
      <h1>{title}</h1>
      {children}
    </main>
  );
}

function Login() {
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const login = useMutation({
    mutationFn: () => call<User>('POST', '/login', { name, password }),
    onSuccess: forgetUser,
  });
  return (
    <Welcoming title="Log in to OMGMedia">
      <form
        onSubmit={(e) => {
          e.preventDefault();
          login.mutate();
        }}
      >
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="username" required autoFocus />
        <Field label="Password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required />
        {login.error && <p role="alert">{login.error.message}</p>}
        <button type="submit" className="primary" disabled={login.isPending}>
          Log in
        </button>
      </form>
    </Welcoming>
  );
}

function Setup({ codeNeeded }: { codeNeeded: boolean }) {
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [again, setAgain] = useState('');
  const [code, setCode] = useState('');
  const setup = useMutation({
    mutationFn: async () => {
      if (password !== again) throw new Error("The two passwords aren't the same.");
      return call<User>('POST', '/setup', { name, password, code: code.trim().toUpperCase() });
    },
    onSuccess: forgetUser,
  });
  return (
    <Welcoming title="Set up OMGMedia">
      <p>Create the first account. It can manage the server and add other people.</p>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setup.mutate();
        }}
      >
        {codeNeeded && (
          <Field label="Setup code" hint="This proves the server is yours. Look for setup_code in its log." value={code} onChange={(e) => setCode(e.target.value)} autoComplete="off" autoCapitalize="characters" required autoFocus />
        )}
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="username" required autoFocus={!codeNeeded} />
        <Field label="Password" hint="At least 8 characters." type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" minLength={8} required />
        <Field label="Password again" type="password" value={again} onChange={(e) => setAgain(e.target.value)} autoComplete="new-password" required />
        {setup.error && <p role="alert">{setup.error.message}</p>}
        <button type="submit" className="primary" disabled={setup.isPending}>
          Create account
        </button>
      </form>
    </Welcoming>
  );
}
