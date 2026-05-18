module.exports = {
  root: true,
  parser: '@typescript-eslint/parser',
  parserOptions: {
    ecmaVersion: 2022,
    sourceType: 'module',
    project: ['./tsconfig.json'],
    tsconfigRootDir: __dirname,
  },
  plugins: ['@typescript-eslint'],
  extends: ['eslint:recommended', 'plugin:@typescript-eslint/recommended'],
  env: { node: true, es2022: true },
  rules: {
    '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_' }],
    '@typescript-eslint/consistent-type-imports': ['error', { prefer: 'type-imports' }],
    'eqeqeq': ['error', 'always'],
  },
  ignorePatterns: ['dist/', 'node_modules/'],
  overrides: [
    {
      files: ['tests/**/*.ts'],
      parserOptions: {
        project: ['./tsconfig.test.json'],
      },
      rules: { '@typescript-eslint/no-explicit-any': 'off' },
    },
    {
      files: ['scripts/**/*.mjs', 'scripts/**/*.js'],
      parserOptions: { project: null },
      rules: {},
    },
  ],
};
