package dev.mcgost.mod;

import java.util.Properties;

/** Properties loader that rejects duplicate keys instead of overwriting them. */
final class StrictProperties extends Properties {
    private static final long serialVersionUID = 1L;

    @Override
    public Object put(Object key, Object value) {
        if (containsKey(key)) {
            throw new IllegalArgumentException("duplicate key: " + key);
        }
        return super.put(key, value);
    }
}
