import { checkAccessibility } from './accessibility';
import { admin, expect, pageErrors, playing, test } from './server';

test('guests see public libraries, and only those', async ({ page, browser, server }) => {
  const errors = pageErrors(page, server);
  await server.prepare(page.request, 'videos', 'music');
  await page.goto(`${server.url}/settings`);

  const guests = await browser.newContext({ baseURL: server.url });
  const guest = await guests.newPage();
  errors.push(...pageErrors(guest, server));
  await guest.goto(server.url);
  await expect(guest.getByRole('heading', { name: 'Log in to OMGMedia' })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Look around as a guest' })).toHaveCount(0);

  await page.getByLabel('Enable guest access').check();
  await expect(page.getByText('No library is public yet')).toBeVisible();
  await guest.reload();
  await expect(guest.getByRole('heading', { name: 'Nothing here for guests' })).toBeVisible();
  await checkAccessibility(guest);

  // A library that's made public turns up by itself.
  await page.getByRole('listitem').filter({ hasText: 'Films' }).getByRole('button', { name: 'Edit' }).click();
  await page.getByLabel('Make this library public').check();
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Guests see: Films.')).toBeVisible();
  await checkAccessibility(page);
  await expect(guest.getByRole('main').getByRole('link', { name: /Films/ })).toBeVisible();
  await expect(guest.getByRole('main').getByRole('link')).toHaveCount(1);
  await checkAccessibility(guest);

  // They can play, and nothing else is offered.
  await guest.getByRole('main').getByRole('link', { name: /Films/ }).click();
  await guest.getByRole('link', { name: /Long Film/ }).click();
  await expect(guest.getByRole('heading', { name: 'Long Film' })).toBeVisible();
  for (const name of ['Add to playlist', 'Edit', 'Mark as watched', 'Play on…']) await expect(guest.getByRole('button', { name })).toHaveCount(0);
  await expect(guest.getByRole('link', { name: 'Playlists' })).toHaveCount(0);
  await checkAccessibility(guest);
  await guest.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(guest)).time).toBeGreaterThan(1);
  await guest.getByRole('button', { name: 'Close' }).click();
  await expect(guest.getByRole('heading', { name: 'Long Film' })).toBeVisible(); // playing didn't end in the login form

  // Logging in leads back to the same page, with everything there.
  const film = guest.url();
  await guest.getByRole('link', { name: 'Log in' }).click();
  await expect(guest.getByRole('button', { name: 'Look around as a guest' })).toBeVisible();
  await checkAccessibility(guest);
  await guest.getByLabel('Name').fill(admin.name);
  await guest.getByLabel('Password').fill(admin.password);
  await guest.getByRole('button', { name: 'Log in' }).click();
  await expect(guest.getByRole('button', { name: 'Add to playlist' })).toBeVisible();
  expect(guest.url()).toBe(film);

  // And after logging out, they can go back to looking around.
  await guest.getByLabel('Settings').click();
  await guest.getByRole('button', { name: 'Log out' }).click();
  await guest.getByRole('button', { name: 'Look around as a guest' }).click();
  await expect(guest.getByRole('link', { name: 'Log in' })).toBeVisible();
  await expect(guest.getByRole('main').getByRole('link')).toHaveCount(1);

  // Turning it off sends them to the login form.
  await page.getByLabel('Enable guest access').uncheck();
  await expect(guest.getByRole('heading', { name: 'Log in to OMGMedia' })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Look around as a guest' })).toHaveCount(0);
  await guests.close();
  expect(errors).toEqual([]);
});
