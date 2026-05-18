import { Router } from 'express';
import type { Response } from 'express';
import type { z } from 'zod';
import { validateDag } from '@helmsman/shared-types';
import { requireAuth } from '../auth/middleware.js';
import {
  createWorkflowWithVersion,
  deleteWorkflow,
  getLatestVersion,
  getVersion,
  getWorkflowForUser,
  listVersions,
  listWorkflowsForUser,
  snapshotNewVersion,
} from '../db/workflows.js';
import {
  createWorkflowBodySchema,
  positiveIntParamSchema,
  updateWorkflowBodySchema,
  uuidParamSchema,
} from './schemas.js';

export const workflowsRouter = Router();

workflowsRouter.use(requireAuth);

// ─── POST /workflows ────────────────────────────────────────────────────────
workflowsRouter.post('/', async (req, res) => {
  const parsed = createWorkflowBodySchema.safeParse(req.body);
  if (!parsed.success) return sendValidationError(res, parsed.error);

  const dagCheck = validateDag(parsed.data.dag);
  if (!dagCheck.ok) {
    return res.status(422).json({ error: 'invalid_dag', errors: dagCheck.errors });
  }

  const { workflow, version } = await createWorkflowWithVersion(
    req.user!.id,
    parsed.data.name,
    dagCheck.dag,
  );
  res.status(201).json({
    workflow: {
      id: workflow.id,
      name: workflow.name,
      created_at: workflow.created_at,
      updated_at: workflow.updated_at,
    },
    version: { version: version.version, created_at: version.created_at },
  });
});

// ─── GET /workflows ─────────────────────────────────────────────────────────
workflowsRouter.get('/', async (req, res) => {
  const rows = await listWorkflowsForUser(req.user!.id);
  res.json({
    workflows: rows.map((r) => ({
      id: r.id,
      name: r.name,
      current_version: r.current_version,
      created_at: r.created_at,
      updated_at: r.updated_at,
    })),
  });
});

// ─── GET /workflows/:id ─────────────────────────────────────────────────────
workflowsRouter.get('/:id', async (req, res) => {
  const id = parseUuid(req.params.id);
  if (!id) return res.status(404).json({ error: 'not_found' });

  const workflow = await getWorkflowForUser(req.user!.id, id);
  if (!workflow) return res.status(404).json({ error: 'not_found' });

  const version = await getLatestVersion(workflow.id);
  res.json({
    workflow: {
      id: workflow.id,
      name: workflow.name,
      created_at: workflow.created_at,
      updated_at: workflow.updated_at,
    },
    version: version
      ? {
          version: version.version,
          dag_json: version.dag_json,
          created_at: version.created_at,
        }
      : null,
  });
});

// ─── PUT /workflows/:id ─────────────────────────────────────────────────────
workflowsRouter.put('/:id', async (req, res) => {
  const id = parseUuid(req.params.id);
  if (!id) return res.status(404).json({ error: 'not_found' });

  const workflow = await getWorkflowForUser(req.user!.id, id);
  if (!workflow) return res.status(404).json({ error: 'not_found' });

  const parsed = updateWorkflowBodySchema.safeParse(req.body);
  if (!parsed.success) return sendValidationError(res, parsed.error);

  const dagCheck = validateDag(parsed.data.dag);
  if (!dagCheck.ok) {
    return res.status(422).json({ error: 'invalid_dag', errors: dagCheck.errors });
  }

  const newVersion = await snapshotNewVersion(workflow.id, dagCheck.dag, parsed.data.name);
  res.json({
    version: {
      version: newVersion.version,
      created_at: newVersion.created_at,
    },
  });
});

// ─── DELETE /workflows/:id ──────────────────────────────────────────────────
workflowsRouter.delete('/:id', async (req, res) => {
  const id = parseUuid(req.params.id);
  if (!id) return res.status(404).json({ error: 'not_found' });

  try {
    const deleted = await deleteWorkflow(req.user!.id, id);
    if (!deleted) return res.status(404).json({ error: 'not_found' });
    res.status(204).end();
  } catch (err) {
    if (isPgError(err) && err.code === '23503') {
      // Foreign-key violation — runs reference workflow_versions (Sprint 7+).
      return res.status(409).json({
        error: 'has_runs',
        message: 'Cannot delete a workflow that has runs; cancel them first.',
      });
    }
    throw err;
  }
});

// ─── GET /workflows/:id/versions ────────────────────────────────────────────
workflowsRouter.get('/:id/versions', async (req, res) => {
  const id = parseUuid(req.params.id);
  if (!id) return res.status(404).json({ error: 'not_found' });

  const workflow = await getWorkflowForUser(req.user!.id, id);
  if (!workflow) return res.status(404).json({ error: 'not_found' });

  const versions = await listVersions(workflow.id);
  res.json({ versions });
});

// ─── GET /workflows/:id/versions/:n ─────────────────────────────────────────
workflowsRouter.get('/:id/versions/:n', async (req, res) => {
  const id = parseUuid(req.params.id);
  if (!id) return res.status(404).json({ error: 'not_found' });

  const n = positiveIntParamSchema.safeParse(req.params.n);
  if (!n.success) return res.status(404).json({ error: 'not_found' });

  const workflow = await getWorkflowForUser(req.user!.id, id);
  if (!workflow) return res.status(404).json({ error: 'not_found' });

  const version = await getVersion(workflow.id, n.data);
  if (!version) return res.status(404).json({ error: 'not_found' });

  res.json({
    version: {
      version: version.version,
      dag_json: version.dag_json,
      created_at: version.created_at,
    },
  });
});

// ─── helpers ────────────────────────────────────────────────────────────────

function parseUuid(raw: string | undefined): string | null {
  if (!raw) return null;
  return uuidParamSchema.safeParse(raw).success ? raw : null;
}

function sendValidationError(res: Response, err: z.ZodError): Response {
  const fields: Record<string, string> = {};
  for (const issue of err.issues) {
    const path = issue.path.join('.');
    if (!(path in fields)) fields[path] = issue.message;
  }
  return res.status(422).json({ error: 'validation_failed', fields });
}

interface PgError {
  code?: string;
}

function isPgError(e: unknown): e is PgError {
  return typeof e === 'object' && e !== null && 'code' in e;
}
