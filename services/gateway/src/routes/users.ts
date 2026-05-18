import { Router } from 'express';
import { findUserById, toPublicUser } from '../db/users.js';
import { requireAuth } from '../auth/middleware.js';

export const usersRouter = Router();

usersRouter.get('/me', requireAuth, async (req, res) => {
  const userId = req.user?.id;
  if (!userId) {
    res.status(401).json({ error: 'unauthorized' });
    return;
  }
  const row = await findUserById(userId);
  if (!row) {
    res.status(404).json({ error: 'user_not_found' });
    return;
  }
  res.json({ user: toPublicUser(row) });
});
