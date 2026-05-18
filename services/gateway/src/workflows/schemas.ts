import { z } from 'zod';
import { dagSchema } from '@helmsman/shared-types';

export const createWorkflowBodySchema = z.object({
  name: z.string().min(1).max(200),
  dag: dagSchema,
});

export const updateWorkflowBodySchema = z.object({
  name: z.string().min(1).max(200).optional(),
  dag: dagSchema,
});

export type CreateWorkflowBody = z.infer<typeof createWorkflowBodySchema>;
export type UpdateWorkflowBody = z.infer<typeof updateWorkflowBodySchema>;

export const uuidParamSchema = z.string().uuid();
export const positiveIntParamSchema = z.coerce.number().int().positive();
