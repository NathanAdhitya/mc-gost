package dev.mcgost.mod.util;

import java.io.IOException;
import java.io.StringReader;
import java.util.Properties;

/** Properties parser that rejects duplicate keys instead of overwriting them. */
public final class StrictProperties extends Properties {
    private static final long serialVersionUID = 1L;

    public static StrictProperties parse(String text) throws IOException {
        StrictProperties properties = new StrictProperties();
        properties.load(new StringReader(text));
        return properties;
    }

    @Override
    public Object put(Object key, Object value) {
        if (containsKey(key)) {
            throw new IllegalArgumentException("duplicate key: " + key);
        }
        return super.put(key, value);
    }
}
