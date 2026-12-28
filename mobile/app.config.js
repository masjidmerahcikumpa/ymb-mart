module.exports = ({ config }) => {
  const isStaging = process.env.APP_VARIANT === 'staging';
  return {
    ...config,
    name: isStaging ? 'BMart Dev' : config.name,
    scheme: isStaging ? 'bmart-dev' : config.scheme,
    android: {
      ...config.android,
      package: isStaging
        ? 'com.masjidmerah.ymbmart.dev'
        : config.android.package,
    },
  };
};
